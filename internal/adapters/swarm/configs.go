package swarm

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Swarm ne sait pas non plus changer un fichier de configuration. Nexora crée
// donc « nom.v2 », « nom.v3 ». Les anciennes versions restent, pour pouvoir y
// revenir. L'original n'est jamais recréé avec un autre contenu : redéployer
// une stack dont le fichier diffère échouerait.
const labelConfig = "nexora.config" // nom d'origine

var _ core.ConfigKeeper = (*Reader)(nil)

type configFamily struct {
	base string
	list []swarm.Config // de la plus récente à la plus ancienne
}

// configVersion lit le numéro d'un fichier. L'original est la version 1.
func configVersion(c swarm.Config) int {
	n, _ := strconv.Atoi(c.Spec.Labels[labelVersion])
	return max(n, 1)
}

func configBase(c swarm.Config) string { return cmp.Or(c.Spec.Labels[labelConfig], c.Spec.Name) }

func configFamilies(list []swarm.Config) []configFamily {
	groups := map[string][]swarm.Config{}
	for _, c := range list {
		groups[configBase(c)] = append(groups[configBase(c)], c)
	}
	out := make([]configFamily, 0, len(groups))
	for _, base := range slices.Sorted(maps.Keys(groups)) {
		g := groups[base]
		slices.SortFunc(g, func(a, b swarm.Config) int {
			return cmp.Or(cmp.Compare(configVersion(b), configVersion(a)), b.CreatedAt.Compare(a.CreatedAt))
		})
		out = append(out, configFamily{base, g})
	}
	return out
}

func (f configFamily) stale(id string) bool {
	return slices.IndexFunc(f.list, func(c swarm.Config) bool { return c.ID == id }) > 0
}

func configRefs(s swarm.Service) []*swarm.ConfigReference {
	if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
		return c.Configs
	}
	return nil
}

func (f configFamily) sealed(services []swarm.Service) core.Sealed {
	last, first := f.list[0], f.list[len(f.list)-1]
	out := core.Sealed{ID: last.ID, Name: f.base, Stack: last.Spec.Labels[labelStack], CreatedAt: first.CreatedAt, UpdatedAt: last.CreatedAt,
		Version: configVersion(last), Outdated: []string{}}
	for _, s := range services {
		if slices.ContainsFunc(configRefs(s), func(r *swarm.ConfigReference) bool { return f.stale(r.ConfigID) }) {
			out.Outdated = append(out.Outdated, s.ID)
		}
	}
	// Un fichier de stack contient le texte : le redéployer remet l'original.
	out.Reverts = len(f.list) > 1 && out.Stack != ""
	return out
}

func (r *Reader) findConfig(ctx context.Context, id string) (configFamily, error) {
	list, err := r.docker.ConfigList(ctx, client.ConfigListOptions{})
	if err != nil {
		return configFamily{}, fmt.Errorf("lire les fichiers : %w", err)
	}
	for _, f := range configFamilies(list.Items) {
		if !slices.ContainsFunc(f.list, func(c swarm.Config) bool { return c.ID == id }) {
			continue
		}
		if isOwn(f.base, f.list[0].Spec.Labels) {
			return configFamily{}, core.Refusal("Ce fichier sert à Nexora et ne se modifie pas ici.")
		}
		return f, nil
	}
	return configFamily{}, core.ErrNotFound
}

func (r *Reader) ReadConfig(ctx context.Context, id, _ string) (core.ConfigFile, error) {
	f, err := r.findConfig(ctx, id)
	if err != nil {
		return core.ConfigFile{}, err
	}
	if !utf8.Valid(f.list[0].Spec.Data) {
		return core.ConfigFile{}, core.Refusal("Ce fichier n'est pas du texte. Il ne s'affiche pas ici.")
	}
	out := core.ConfigFile{Name: f.base, Keys: []string{}, Version: configVersion(f.list[0]), Content: string(f.list[0].Spec.Data), Older: []core.ConfigVersion{}}
	for _, c := range f.list[1:] {
		out.Older = append(out.Older, core.ConfigVersion{Version: configVersion(c), At: c.CreatedAt, Content: string(c.Spec.Data)})
	}
	return out, nil
}

func (r *Reader) WriteConfig(ctx context.Context, id string, o core.ConfigOrder) (core.SecretChange, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	out := core.SecretChange{Relaunched: []string{}, Failed: []string{}}
	f, err := r.findConfig(ctx, id)
	if err != nil {
		return out, err
	}
	if o.Content != nil {
		last := f.list[0]
		if configVersion(last) != o.Base {
			return out, core.ErrMovedOn
		}
		if string(last.Spec.Data) == *o.Content {
			return out, core.Refusal("Le contenu n'a pas changé.")
		}
		spec := last.Spec
		n := configVersion(last) + 1
		spec.Labels = maps.Clone(spec.Labels)
		if spec.Labels == nil {
			spec.Labels = map[string]string{}
		}
		spec.Name, spec.Data = versionName(f.base, n), []byte(*o.Content)
		spec.Labels[labelConfig], spec.Labels[labelVersion] = f.base, strconv.Itoa(n)
		made, err := r.docker.ConfigCreate(ctx, client.ConfigCreateOptions{Spec: spec})
		if err != nil {
			return out, fmt.Errorf("créer la nouvelle version : %w", err)
		}
		f.list = slices.Insert(f.list, 0, swarm.Config{ID: made.ID, Spec: spec})
	}
	for _, s := range o.Services {
		changed, err := r.moveConfig(ctx, f, s)
		switch {
		case err != nil:
			slog.Error("relancer un service avec un nouveau fichier", "service", s, "fichier", f.base, "erreur", err)
			out.Failed = append(out.Failed, s)
		case changed:
			out.Relaunched = append(out.Relaunched, s)
		}
	}
	// Swarm refuse de retirer un fichier encore utilisé : il reste alors en place.
	for _, c := range f.list[min(len(f.list), core.KeptVersions+1):] {
		if c.Spec.Name != f.base {
			_, _ = r.docker.ConfigRemove(ctx, c.ID, client.ConfigRemoveOptions{})
		}
	}
	return out, nil
}

func (r *Reader) moveConfig(ctx context.Context, f configFamily, id string) (bool, error) {
	for try := 0; ; try++ {
		res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
		if err != nil {
			return false, err
		}
		s, before, changed := res.Service, cloneSpec(res.Service.Spec), false
		for _, ref := range configRefs(s) {
			if f.stale(ref.ConfigID) {
				ref.ConfigID, ref.ConfigName, changed = f.list[0].ID, f.list[0].Spec.Name, true
			}
		}
		if !changed {
			return false, nil
		}
		r.soften(ctx, &s, false)
		if err := r.rest(ctx, &s); err != nil {
			return false, err
		}
		_, err = r.docker.ServiceUpdate(ctx, id, client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, RegistryAuthFrom: swarm.RegistryAuthFromSpec})
		if err == nil {
			r.remember(ctx, before, s.Spec)
			return true, nil
		}
		if try == 3 || !strings.Contains(err.Error(), "out of sequence") {
			return false, err
		}
	}
}
