package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/composefile"
	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelFiles   = "com.docker.compose.project.config_files"
	labelDir     = "com.docker.compose.project.working_dir"
	labelEnvFile = "com.docker.compose.project.environment_file"
	labelHash    = "com.docker.compose.config-hash"
)

var unset = regexp.MustCompile(`The \\?"([A-Za-z_]\w*)\\?" variable is not set`)

// composeProject est un service Compose et ce qu'il faut pour le relancer.
type composeProject struct {
	composefile.Project
	paths, envs []string
	list        []container.Summary
}

func splitPaths(s string) []string {
	return slices.DeleteFunc(strings.Split(s, ","), func(p string) bool { return p == "" })
}

// openCompose lit les fichiers d'un service, avec un conteneur qui ne voit que
// leurs dossiers.
func (r *Reader) openCompose(ctx context.Context, list []container.Summary) (composeProject, error) {
	l := list[0].Labels
	c := composeProject{
		Project: composefile.Project{Name: l[labelProject], Service: l[labelComposed], Dir: l[labelDir]},
		paths:   splitPaths(l[labelFiles]), envs: splitPaths(l[labelEnvFile]), list: list,
	}
	if isOwn(c.Name+"_"+c.Service, l) {
		return c, errOwn
	}
	if len(c.paths) == 0 || c.Dir == "" {
		return c, core.Refusal("Docker ne sait plus quel fichier décrit ce service. Relancez-le une fois avec « docker compose up -d ».")
	}
	for _, p := range append([]string{c.Dir}, c.paths...) {
		if !path.IsAbs(p) || path.Clean(p) == "/" || path.Dir(path.Clean(p)) == "/" && p != c.Dir {
			return c, core.Refusal("L'emplacement de ce fichier ne permet pas de le modifier d'ici : " + p)
		}
	}
	out, _, code, err := r.job(ctx, job{args: append([]string{"compose-file", "read"}, c.paths...), mounts: c.mounts(true)})
	if errdefs.IsInvalidArgument(err) && strings.Contains(err.Error(), "bind source path does not exist") {
		return c, core.Refusal("Le fichier de ce service n'est pas sur le serveur (" + c.paths[0] + "). S'il a été créé depuis Portainer, modifiez-le dans Portainer.")
	}
	if err != nil {
		return c, err
	}
	if code != 0 || json.Unmarshal([]byte(out), &c.Files) != nil {
		return c, core.Refusal("Le fichier de ce service est introuvable ou illisible : " + strings.Join(c.paths, ", "))
	}
	return c, nil
}

// mounts donne accès aux dossiers du projet, sous le même chemin que sur le serveur.
func (c composeProject) mounts(readOnly bool) []mount.Mount {
	dirs := []string{path.Clean(c.Dir)}
	for _, p := range append(slices.Clone(c.paths), c.envs...) {
		dirs = append(dirs, path.Dir(path.Clean(p)))
	}
	slices.Sort(dirs)
	out := []mount.Mount{}
	for _, d := range slices.Compact(dirs) {
		out = append(out, mount.Mount{Type: mount.TypeBind, Source: d, Target: d, ReadOnly: readOnly})
	}
	return out
}

// job est une commande lancée dans un conteneur jetable.
type job struct {
	image   string // celle de Nexora par défaut
	entry   string // /nexora par défaut
	args    []string
	mounts  []mount.Mount
	stdin   io.Reader
	docker  bool   // Compose a besoin de parler à Docker
	network string // aucun par défaut
	memory  int64
	env     []string
	labels  map[string]string
	host    bool // agit sur le serveur lui-même : réservé à K3s
}

func (r *Reader) job(ctx context.Context, j job) (stdout, stderr string, code int64, err error) {
	image := j.image
	if image == "" {
		if image, err = r.ownImage(ctx); err != nil {
			return "", "", 0, err
		}
	}
	conf := &container.Config{
		Image: image, Cmd: j.args, User: "0:0", Labels: map[string]string{labelStack: ownStack},
		OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	}
	host := &container.HostConfig{
		Mounts: j.mounts, NetworkMode: "none", ReadonlyRootfs: true,
		// Le dossier du projet appartient souvent à un autre compte que root.
		CapDrop: []string{"ALL"}, CapAdd: []string{"DAC_OVERRIDE", "CHOWN", "FOWNER"},
		SecurityOpt: []string{"no-new-privileges"},
		LogConfig:   container.LogConfig{Type: "none"},
		Resources:   container.Resources{Memory: j.memory},
	}
	if j.network != "" {
		host.NetworkMode = container.NetworkMode(j.network)
	}
	conf.Env = j.env
	maps.Copy(conf.Labels, j.labels)
	if j.entry != "" {
		conf.Entrypoint = []string{j.entry}
	}
	if j.host {
		host.Privileged, host.PidMode, host.NetworkMode = true, "host", "host"
		host.CapDrop, host.CapAdd, host.SecurityOpt = nil, nil, nil
	}
	if j.docker {
		conf.Env = []string{"HOME=/run/nexora", "DOCKER_CONFIG=/run/nexora"}
		host.Tmpfs = map[string]string{"/run/nexora": ""}
		host.Mounts = append(slices.Clone(host.Mounts), mount.Mount{Type: mount.TypeBind, Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"})
	}
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{Config: conf, HostConfig: host})
	if err != nil {
		return "", "", 0, err
	}
	defer func() {
		if _, err := r.docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Warn("retirer un conteneur jetable", "erreur", err)
		}
	}()
	pipe, err := r.docker.ContainerAttach(ctx, made.ID, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return "", "", 0, err
	}
	defer pipe.Close()
	stop := context.AfterFunc(ctx, pipe.Close)
	defer stop()
	wait := r.docker.ContainerWait(ctx, made.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		return "", "", 0, err
	}
	if j.stdin != nil {
		if _, err := io.Copy(pipe.Conn, j.stdin); err != nil {
			return "", "", 0, err
		}
	}
	if err := pipe.CloseWrite(); err != nil {
		return "", "", 0, err
	}
	var out, problems bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &problems, pipe.Reader); err != nil {
		return "", "", 0, err
	}
	select {
	case err := <-wait.Error:
		return "", "", 0, err
	case end := <-wait.Result:
		return out.String(), problems.String(), end.StatusCode, nil
	}
}

// runTool lance Docker Compose sur le projet. candidate remplace le texte d'un
// fichier sans l'écrire.
func (r *Reader) runTool(ctx context.Context, c composeProject, at int, candidate string, args ...string) (stdout, stderr string, err error) {
	j := job{entry: "/docker-compose", docker: true, mounts: c.mounts(true), args: []string{"--project-name", c.Name, "--project-directory", c.Dir}}
	for _, e := range c.envs {
		j.args = append(j.args, "--env-file", e)
	}
	for i, p := range c.paths {
		if candidate != "" && i == at {
			p, j.stdin = "-", strings.NewReader(candidate)
		}
		j.args = append(j.args, "-f", p)
	}
	j.args = append(j.args, args...)
	stdout, stderr, code, err := r.job(ctx, j)
	if err != nil {
		return "", "", err
	}
	if code != 0 {
		return stdout, stderr, core.Refusal("Docker Compose a refusé : " + reason(stderr))
	}
	return stdout, stderr, nil
}

// reason garde la phrase utile, sans valeur sensible.
func reason(s string) string {
	list := strings.Split(strings.TrimSpace(s), "\n")
	last := strings.TrimSpace(list[len(list)-1])
	last = strings.TrimPrefix(last, "Error response from daemon: ")
	if core.IsSensitive("", last) || last == "" {
		return "la raison n'est pas affichée car elle peut contenir un mot de passe."
	}
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "…"
	}
	return last
}

// plan prépare le nouveau texte et le fait vérifier par Compose.
func (r *Reader) plan(ctx context.Context, c composeProject, d core.Draft) (at int, text string, err error) {
	vols, err := r.docker.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return 0, "", err
	}
	names := []string{}
	for _, v := range vols.Items {
		names = append(names, v.Name)
	}
	at, text, err = c.Edit(d, names)
	if err != nil {
		return 0, "", err
	}
	_, warned, err := r.runTool(ctx, c, at, text, "config", "--quiet")
	if err != nil {
		return 0, "", err
	}
	if m := unset.FindStringSubmatch(warned); m != nil {
		return 0, "", core.Refusal("La variable " + m[1] + " du fichier n'a pas de valeur. Elle a sans doute été donnée à la main au dernier lancement : ajoutez-la au fichier .env du projet.")
	}
	return at, text, nil
}

// PreviewFile montre ce qui changera, sans rien écrire.
func (r *Reader) PreviewFile(ctx context.Context, id string, d core.Draft) (core.FilePreview, error) {
	list, err := r.composedList(ctx, id)
	if err != nil {
		return core.FilePreview{}, err
	}
	c, err := r.openCompose(ctx, list)
	if err != nil {
		return core.FilePreview{}, err
	}
	at, text, err := r.plan(ctx, c, d)
	if err != nil {
		return core.FilePreview{}, err
	}
	out := core.FilePreview{Path: c.paths[at], Lines: composefile.Diff(c.Files[at].Text, text), Notes: []string{}}
	if hash, _, err := r.runTool(ctx, c, at, "", "config", "--hash", c.Service); err == nil {
		if f := strings.Fields(hash); len(f) == 2 && f[1] != list[0].Labels[labelHash] {
			out.Notes = append(out.Notes, "Ce fichier semble avoir changé depuis le dernier lancement du service. Ces autres changements s'appliqueront aussi.")
		}
	}
	return out, nil
}

func (r *Reader) composedList(ctx context.Context, id string) ([]container.Summary, error) {
	all, err := r.composeContainers(ctx)
	if err != nil {
		return nil, err
	}
	if all[id] == nil {
		return nil, core.ErrNotFound
	}
	return all[id], nil
}

// updateCompose écrit le fichier puis relance le service. Si le service ne
// repart pas, l'ancien fichier et l'ancien service reviennent.
func (r *Reader) updateCompose(ctx context.Context, list []container.Summary, o core.DraftOrder) error {
	c, err := r.openCompose(ctx, list)
	if err != nil {
		return err
	}
	at, text, err := r.plan(ctx, c, o.Draft)
	if err != nil {
		return err
	}
	if have, err := c.Draft(); err == nil && (o.Draft.Refresh || have.Image != o.Draft.Image) && !have.File.FixedImage {
		if err := r.pull(ctx, o.Draft.Image, o.Auth); err != nil {
			return err
		}
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	healthy := slices.ContainsFunc(list, func(x container.Summary) bool { return x.State == container.StateRunning })
	extra, err := r.extraNetworks(ctx, list)
	if err != nil {
		return err
	}
	old := c.Files[at].Text
	if old != text {
		name := fmt.Sprintf("compose/%s/%s-%s", c.Name, time.Now().UTC().Format("2006-01-02-150405"), path.Base(c.paths[at]))
		if err := (hostDisk{r}).write(ctx, map[string][]byte{name: []byte(old)}); err != nil {
			return fmt.Errorf("copier l'ancien fichier : %w", err)
		}
		if err := r.writeCompose(ctx, c, at, old, text); err != nil {
			return err
		}
	}
	failed := r.upCompose(ctx, c, healthy, extra)
	if failed == nil || old == text {
		return failed
	}
	// Le temps a pu manquer : le retour a droit au sien.
	back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	if err := errors.Join(r.writeCompose(back, c, at, text, old), r.upCompose(back, c, false, extra)); err != nil {
		slog.Error("remettre un service Compose", "service", c.Name+"_"+c.Service, "erreur", err)
		return core.Refusal(sentence(failed) + " L'ancien réglage n'a pas pu être remis : l'ancien fichier est dans " + SaveDir + "/compose/" + c.Name + ".")
	}
	return core.Refusal(sentence(failed) + " L'ancien fichier et l'ancien service sont de retour.")
}

func sentence(err error) string {
	var said core.Refusal
	if errors.As(err, &said) {
		return strings.TrimRight(string(said), ". ") + "."
	}
	slog.Warn("relancer un service Compose", "erreur", err)
	return "Le service n'a pas pu être relancé."
}

func (r *Reader) writeCompose(ctx context.Context, c composeProject, at int, old, text string) error {
	b, err := json.Marshal(composefile.WriteOrder{Path: c.paths[at], Old: old, New: text})
	if err != nil {
		return err
	}
	_, problems, code, err := r.job(ctx, job{args: []string{"compose-file", "write"}, mounts: c.mounts(false), stdin: bytes.NewReader(b)})
	if err != nil {
		return err
	}
	if code != 0 {
		slog.Warn("écrire un fichier Compose", "fichier", c.paths[at], "erreur", strings.TrimSpace(problems))
		return core.Refusal("Le fichier " + c.paths[at] + " n'a pas pu être écrit. Il a peut-être changé entre-temps, ou son dossier est protégé.")
	}
	return nil
}

func (r *Reader) upCompose(ctx context.Context, c composeProject, check bool, extra map[string][]string) error {
	up := []string{"up", "--detach", "--no-deps", "--no-build"}
	if _, _, err := r.runTool(ctx, c, 0, "", append(slices.Clone(up), c.Service)...); err != nil {
		return err
	}
	list, err := r.composedAgain(ctx, c)
	if err != nil {
		return err
	}
	if err := r.rejoin(ctx, list, extra); err != nil {
		return err
	}
	if check {
		if err := r.settled(ctx, c); err != nil {
			return err
		}
	}
	// Ceux qui vivent dans son réseau doivent être recréés avec lui.
	if follow := c.Followers(); len(follow) > 0 {
		_, _, err = r.runTool(ctx, c, 0, "", append(up, follow...)...)
	}
	return err
}

func (r *Reader) composedAgain(ctx context.Context, c composeProject) ([]container.Summary, error) {
	all, err := r.composeContainers(ctx)
	if err != nil {
		return nil, err
	}
	for _, list := range all {
		if l := list[0].Labels; l[labelProject] == c.Name && l[labelComposed] == c.Service {
			return list, nil
		}
	}
	return nil, core.Refusal("Docker Compose n'a créé aucun conteneur pour ce service.")
}

// extraNetworks retient les réseaux ajoutés hors du fichier : Compose ne les
// connaît pas et les oublierait.
func (r *Reader) extraNetworks(ctx context.Context, list []container.Summary) (map[string][]string, error) {
	out := map[string][]string{}
	for _, c := range list {
		res, err := r.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil {
			return nil, err
		}
		if res.Container.NetworkSettings == nil {
			continue
		}
		for name, e := range res.Container.NetworkSettings.Networks {
			out[name] = slices.DeleteFunc(slices.Clone(e.Aliases), func(a string) bool { return strings.HasPrefix(c.ID, a) })
		}
	}
	return out, nil
}

func (r *Reader) rejoin(ctx context.Context, list []container.Summary, want map[string][]string) error {
	have := summaryNetworks(list[0])
	all, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	for name, aliases := range want {
		i := slices.IndexFunc(all.Items, func(n network.Summary) bool { return n.Name == name })
		if slices.Contains(have, name) || i < 0 || slices.Contains([]string{"host", "none", "bridge"}, name) {
			continue
		}
		if err := r.connect(ctx, all.Items[i].Network, list, aliases); err != nil {
			return core.Refusal("Le service n'a pas pu rejoindre le réseau " + name + ".")
		}
	}
	return nil
}

// settled attend que le service tienne debout.
func (r *Reader) settled(ctx context.Context, c composeProject) error {
	for began := time.Now(); ; {
		list, err := r.composedAgain(ctx, c)
		if err != nil {
			return err
		}
		starting := false
		for _, x := range list {
			res, err := r.docker.ContainerInspect(ctx, x.ID, client.ContainerInspectOptions{})
			if errdefs.IsNotFound(err) {
				starting = true
				continue
			}
			if err != nil {
				return err
			}
			s := res.Container.State
			switch {
			case s == nil:
			case res.Container.RestartCount > 0 || s.Restarting || !s.Running && s.ExitCode != 0:
				return core.Refusal("Le service s'arrête juste après son lancement avec ces réglages.")
			case s.Health != nil && s.Health.Status == container.Unhealthy:
				return core.Refusal("Le service démarre mais son contrôle de santé échoue avec ces réglages.")
			case s.Health != nil && s.Health.Status == container.Starting:
				starting = true
			}
		}
		if past := time.Since(began); past > 8*time.Second && !starting || past > 40*time.Second {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r *Reader) pull(ctx context.Context, image string, auth *core.RegistryAuth) error {
	res, err := r.docker.ImagePull(ctx, image, client.ImagePullOptions{RegistryAuth: encodeAuth(auth)})
	if err == nil {
		defer res.Close()
		err = res.Wait(ctx)
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return core.Refusal("Le téléchargement de l'image prend trop de temps. Il reprendra où il en est au prochain essai. Rien n'a changé.")
	}
	slog.Warn("télécharger une image", "image", image, "erreur", err)
	return core.Refusal("L'image " + image + " n'a pas pu être téléchargée : version inexistante, registre privé ou injoignable. Rien n'a changé.")
}
