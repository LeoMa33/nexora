package swarm

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// composeList rend les conteneurs d'un service Compose, ou rien si ce n'en est pas un.
func (r *Reader) composeList(ctx context.Context, id string) ([]container.Summary, error) {
	if !strings.HasPrefix(id, "c") {
		return nil, nil
	}
	all, err := r.composeContainers(ctx)
	return all[id], err
}

// parkCompose arrête des conteneurs et leur ôte leur règle de relance : après un
// redémarrage du serveur, « always » les remettrait en marche à côté de la copie.
func (r *Reader) parkCompose(ctx context.Context, list []container.Summary) error {
	var (
		wg   sync.WaitGroup
		errs = make([]error, len(list))
	)
	for i, c := range list {
		wg.Go(func() {
			never := container.RestartPolicy{Name: container.RestartPolicyDisabled}
			if _, errs[i] = r.docker.ContainerUpdate(ctx, c.ID, client.ContainerUpdateOptions{RestartPolicy: &never}); errs[i] == nil {
				_, errs[i] = r.docker.ContainerStop(ctx, c.ID, client.ContainerStopOptions{})
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) unparkCompose(ctx context.Context, list []container.Summary, restart string) error {
	for _, c := range list {
		if _, err := r.docker.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
			return explain(err)
		}
		policy := restartPolicy(restart)
		if _, err := r.docker.ContainerUpdate(ctx, c.ID, client.ContainerUpdateOptions{RestartPolicy: &policy}); err != nil {
			return err
		}
	}
	return nil
}

// composeLate nomme un service Compose dont aucun conteneur ne répond encore.
func (r *Reader) composeLate(ctx context.Context, ids []string) (string, error) {
	all, err := r.composeContainers(ctx)
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		list := all[id]
		if list == nil {
			continue
		}
		up := slices.ContainsFunc(list, func(c container.Summary) bool {
			return c.State == container.StateRunning && !strings.Contains(c.Status, "health: starting") && !strings.Contains(c.Status, "unhealthy")
		})
		if !up {
			return list[0].Labels[labelProject] + "_" + list[0].Labels[labelComposed], nil
		}
	}
	return "", nil
}

// InOrder range des services Compose pour qu'aucun ne démarre avant ceux dont il
// dépend. Les autres gardent leur place.
func (r *Reader) InOrder(ctx context.Context, list []core.MoveService) []core.MoveService {
	ids := []string{}
	for _, s := range list {
		ids = append(ids, s.From)
	}
	found, err := r.composedOf(ctx, ids)
	if err != nil {
		return list
	}
	out := []core.MoveService{}
	for _, c := range inOrder(found) {
		out = append(out, list[slices.Index(ids, c.id)])
	}
	return out
}

// fleeting sont les dossiers où un programme écrit sans y tenir.
var fleeting = []string{"/tmp", "/run", "/proc", "/sys", "/dev", "/etc", "/usr", "/bin", "/sbin", "/lib", "/var/run", "/var/log", "/var/cache", "/var/tmp", "/var/lib/nginx", "/var/lib/logrotate", "/var/spool", "/.dockerenv"}

// loose cherche ce que des conteneurs ont écrit hors de tout volume.
func (r *Reader) loose(ctx context.Context, boxes []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := []string{}
	for _, id := range boxes {
		res, err := r.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if err != nil {
			return out
		}
		diff, err := r.docker.ContainerDiff(ctx, id, client.ContainerDiffOptions{})
		if err != nil {
			return out // un simple avertissement ne bloque rien
		}
		mounts := []string{}
		for _, m := range res.Container.Mounts {
			mounts = append(mounts, path.Clean(m.Destination))
		}
		added := []string{}
		for _, c := range diff.Changes {
			if c.Kind == container.ChangeAdd {
				added = append(added, c.Path)
			}
		}
		for _, x := range looseIn(added, mounts) {
			out = core.AddOnce(out, x)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), 4)]
}

// looseIn rend les dossiers des fichiers ajoutés, sans les volumes ni ce qui se
// refait tout seul.
func looseIn(added, mounts []string) []string {
	out := []string{}
	under := func(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
	for _, p := range added {
		if slices.ContainsFunc(fleeting, func(d string) bool { return under(p, d) }) || strings.Contains(p, "cache") || strings.HasPrefix(path.Base(p), ".") ||
			// Docker crée les dossiers qui mènent à un volume.
			slices.ContainsFunc(mounts, func(m string) bool { return under(p, m) || under(m, p) }) {
			continue
		}
		if dir := path.Dir(p); !slices.ContainsFunc(out, func(d string) bool { return under(dir, d) }) {
			out = append(out, dir)
		}
	}
	return out
}
