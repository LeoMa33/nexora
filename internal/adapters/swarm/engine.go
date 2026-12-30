package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/engine"
	"github.com/LeoMa33/nexora/internal/hostrun"
)

// Engine dit quelle version de Docker tourne ici, et laquelle peut la remplacer.
func (r *Reader) Engine(ctx context.Context, fresh bool) (core.EngineSite, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return core.EngineSite{}, err
	}
	a, err := r.engine(ctx, "site", engine.Order{Fresh: fresh})
	if err != nil {
		return a, err
	}
	locked, err := r.locks(ctx, info.Info.Swarm)
	if err != nil {
		return a, err
	}
	if locked {
		a.Blocks = append(a.Blocks, "Swarm est verrouillé au redémarrage : vos services ne reviendraient pas sans la clé. Retirez le verrou, mettez Docker à jour, puis remettez-le.")
	}
	alone, err := r.alone(ctx)
	for _, c := range alone {
		a.Alone = append(a.Alone, strings.TrimPrefix(c.Names[0], "/"))
	}
	return a, err
}

func (r *Reader) locks(ctx context.Context, s swarm.Info) (bool, error) {
	if !s.ControlAvailable {
		return false, nil
	}
	res, err := r.docker.SwarmInspect(ctx, client.SwarmInspectOptions{})
	return res.Swarm.Spec.EncryptionConfig.AutoLockManagers, err
}

// alone liste les conteneurs qui tournent et que Docker ne relancerait pas
// après son redémarrage.
func (r *Reader) alone(ctx context.Context) ([]container.Summary, error) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	out := []container.Summary{}
	for _, c := range list.Items {
		if c.Labels[labelService] != "" || c.Labels[labelStack] == ownStack || len(c.Names) == 0 {
			continue
		}
		res, err := r.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil || res.Container.HostConfig == nil {
			continue // disparu entre-temps
		}
		switch h := res.Container.HostConfig; {
		case h.AutoRemove, h.RestartPolicy.Name == container.RestartPolicyAlways, h.RestartPolicy.Name == container.RestartPolicyUnlessStopped:
		default:
			out = append(out, c)
		}
	}
	return out, nil
}

// UpgradeEngine garde une copie de l'état de Swarm, puis lance la mise à jour.
func (r *Reader) UpgradeEngine(ctx context.Context, o core.EngineOrder) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return err
	}
	s := info.Info.Swarm
	locked, err := r.locks(ctx, s)
	if err != nil {
		return err
	}
	if locked {
		return core.Refusal("Swarm est verrouillé au redémarrage. Retirez d'abord le verrou.")
	}
	if s.ControlAvailable {
		if _, err := r.copyCluster(ctx, info.Info.DockerRootDir, "make"); err != nil {
			return err
		}
	}
	alone, err := r.alone(ctx)
	if err != nil {
		return err
	}
	order := engine.Order{Packages: o.Packages, Before: o.Before, Swarm: s.LocalNodeState == swarm.LocalNodeStateActive}
	for _, c := range alone {
		order.Containers = append(order.Containers, c.ID)
	}
	_, err = r.engine(ctx, "start", order)
	return err
}

func (r *Reader) engine(ctx context.Context, action string, o engine.Order) (core.EngineSite, error) {
	in, err := json.Marshal(o)
	if err != nil {
		return core.EngineSite{}, err
	}
	out, problems, code, err := r.job(ctx, job{args: []string{"engine", action}, host: true, stdin: strings.NewReader(string(in)),
		mounts: []mount.Mount{{Type: mount.TypeBind, Source: "/", Target: hostrun.Root}}})
	if err != nil {
		return core.EngineSite{}, err
	}
	if code != 0 {
		return core.EngineSite{}, core.Refusal("Docker : " + complaint(problems))
	}
	var a engine.Answer
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return a.Site, fmt.Errorf("lire l'examen de Docker : %w", err)
	}
	if a.Refused != "" {
		return a.Site, core.Refusal(a.Refused)
	}
	return a.Site, nil
}
