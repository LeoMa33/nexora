package swarm

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

var _ core.Observer = (*Reader)(nil)

const sensorName = "nexora_mesure"

func (r *Reader) Sensor(ctx context.Context) (core.Sensor, error) {
	res, err := r.docker.ContainerInspect(ctx, sensorName, client.ContainerInspectOptions{})
	switch {
	case errdefs.IsNotFound(err):
		return core.Sensor{}, nil
	case err != nil:
		return core.Sensor{}, err
	case res.Container.State == nil || !res.Container.State.Running:
		return core.Sensor{On: true, Problem: "La mesure du trafic est arrêtée. Désactivez-la, puis réactivez-la."}, nil
	}
	return core.Sensor{On: true}, nil
}

func (r *Reader) TurnSensor(ctx context.Context, on bool) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	if !on {
		return r.dropSensor(ctx)
	}
	image, err := r.ownImage(ctx)
	if err != nil {
		return err
	}
	return r.startSensor(ctx, image)
}

func (r *Reader) dropSensor(ctx context.Context) error {
	_, err := r.docker.ContainerRemove(ctx, sensorName, client.ContainerRemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// startSensor pose la mesure hors de Swarm, qui ne sait pas donner ces droits à
// un service. Elle ne reçoit ni le fichier de Docker ni aucun dossier.
func (r *Reader) startSensor(ctx context.Context, image string) error {
	if err := r.dropSensor(ctx); err != nil {
		return err
	}
	pids := int64(200)
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:   sensorName,
		Config: &container.Config{Image: image, Cmd: []string{"traffic"}, User: "0:0", Labels: map[string]string{labelStack: ownStack}},
		HostConfig: &container.HostConfig{
			NetworkMode: "host", PidMode: "host", CgroupnsMode: "host", ReadonlyRootfs: true,
			// Entrer dans le réseau de chaque conteneur et y lire une copie des paquets.
			CapDrop: []string{"ALL"}, CapAdd: []string{"SYS_ADMIN", "NET_RAW", "NET_ADMIN", "SYS_PTRACE", "DAC_READ_SEARCH"},
			SecurityOpt:   []string{"no-new-privileges", "apparmor=unconfined"},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyAlways},
			// Vos services passent avant la mesure.
			Resources: container.Resources{Memory: 256 << 20, NanoCPUs: 1e9, CPUShares: 128, PidsLimit: &pids},
			// Les requêtes ne sont jamais écrites sur le disque.
			LogConfig: container.LogConfig{Type: "none"},
		},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	enough := errors.New("la mesure répond")
	err = r.sensorLines(ctx, func() error {
		_, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{})
		return err
	}, func([]byte) error { return enough })
	if errors.Is(err, enough) {
		return nil
	}
	if err == nil {
		err = errors.New("la mesure s'est arrêtée")
	}
	cause := err.Error()
	if ctx.Err() != nil {
		cause = "elle ne répond pas"
	}
	return errors.Join(core.Refusal("La mesure du trafic ne peut pas tourner sur ce serveur : "+cause+"."), r.dropSensor(context.WithoutCancel(ctx)))
}

// sensorLines s'attache à la mesure et rend chaque ligne qu'elle écrit.
func (r *Reader) sensorLines(ctx context.Context, begin func() error, each func([]byte) error) error {
	link, err := r.docker.ContainerAttach(ctx, sensorName, client.ContainerAttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return err
	}
	defer link.Close()
	stop := context.AfterFunc(ctx, link.Close)
	defer stop()
	if begin != nil {
		if err := begin(); err != nil {
			return err
		}
	}
	out, in := io.Pipe()
	defer out.Close()
	said := &tail{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := stdcopy.StdCopy(in, said, link.Reader)
		in.CloseWithError(err)
	}()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 8<<20)
	for lines.Scan() {
		if err := each(lines.Bytes()); err != nil {
			return err
		}
	}
	if err := cmp.Or(ctx.Err(), lines.Err()); err != nil {
		return err
	}
	<-done
	if s := strings.TrimSpace(said.String()); s != "" {
		return errors.New(strings.TrimPrefix(s, "Erreur : "))
	}
	return nil
}

// tail garde la fin de ce que la mesure dit de ses difficultés, et le reporte
// dans les logs de l'agent.
type tail struct{ last string }

func (t *tail) Write(b []byte) (int, error) {
	t.last = string(b[max(0, len(b)-300):])
	slog.Warn("mesure du trafic", "message", strings.TrimSpace(t.last))
	return len(b), nil
}

func (t *tail) String() string { return t.last }

// Traffic suit la mesure de ce serveur. Les conteneurs y deviennent des
// services ; ce qui ne vient pas d'un service connu garde sa référence, que le
// cluster Kubernetes traduit ensuite.
func (r *Reader) Traffic(ctx context.Context, emit func(core.Traffic) error) error {
	if s, err := r.Sensor(ctx); err != nil || !s.On || s.Problem != "" {
		return err
	}
	var (
		names map[string]string
		read  time.Time
		bad   error
	)
	node, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return err
	}
	name := func(ref string) string {
		id, ok := strings.CutPrefix(ref, "docker:")
		if !ok {
			return ref
		}
		if _, known := names[id]; !known && time.Since(read) > 2*time.Second {
			list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
			if read = time.Now(); err != nil {
				bad = err
				return ref
			}
			names = map[string]string{}
			for _, c := range list.Items {
				if c.Labels[labelStack] == ownStack {
					continue
				}
				names[c.ID] = cmp.Or(c.Labels[labelService], composeID(node.Info.Swarm.NodeID, c.Labels))
			}
		}
		return cmp.Or(names[id], ref)
	}
	err = r.sensorLines(ctx, nil, func(line []byte) error {
		var t core.Traffic
		if err := json.Unmarshal(line, &t); err != nil {
			return err
		}
		Rename(&t, name)
		if bad != nil {
			return bad
		}
		return emit(t)
	})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// Rename remplace chaque référence d'une mesure.
func Rename(t *core.Traffic, name func(string) string) {
	for i := range t.Flows {
		f := &t.Flows[i]
		f.From, f.To = name(f.From), name(f.To)
	}
	for i := range t.Requests {
		q := &t.Requests[i]
		q.From, q.To = name(q.From), name(q.To)
	}
}

// renewSensor met la mesure à la version de cet agent.
func (r *Reader) renewSensor(ctx context.Context) {
	res, err := r.docker.ContainerInspect(ctx, sensorName, client.ContainerInspectOptions{})
	if err != nil {
		return
	}
	own, err := r.ownImage(ctx)
	if err == nil && own != res.Container.Image {
		r.ops.Lock()
		defer r.ops.Unlock()
		err = r.startSensor(ctx, own)
	}
	if err != nil {
		slog.Error("mettre à jour la mesure du trafic", "erreur", err)
	}
}
