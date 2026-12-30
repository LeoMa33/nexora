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
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Swarm ne sait pas changer la valeur d'un secret : il faut en créer un autre
// et relancer les services avec lui. Nexora crée donc « nom.v1 », « nom.v2 »,
// et n'en montre qu'un. Une fois tous les services passés à la nouvelle
// valeur, le secret d'origine est recréé avec elle, pour qu'un redéploiement
// de la stack ne remette pas l'ancienne.
const (
	labelSecret  = "nexora.secret"  // nom d'origine
	labelVersion = "nexora.version" // numéro de la valeur
	labelTwin    = "nexora.twin"    // identifiant du secret d'origine recréé
	maxName      = 64
	settleLimit  = 10 * time.Minute
	settleEvery  = 2 * time.Second
	ownStack     = "nexora"
)

type secretWork struct {
	mu sync.Mutex
	// pending garde une valeur en mémoire jusqu'à ce que tous les services
	// l'utilisent. Elle n'est jamais écrite sur le disque.
	pending map[string][]byte
}

type family struct {
	base     string
	members  []swarm.Secret
	versions map[string]int // identifiant du secret vers numéro de valeur
	latest   swarm.Secret
}

// families regroupe les versions d'un même secret.
func families(secrets []swarm.Secret) []family {
	groups := map[string]*family{}
	twins := map[string]int{}
	for _, s := range secrets {
		base := cmp.Or(s.Spec.Labels[labelSecret], s.Spec.Name)
		f := groups[base]
		if f == nil {
			f = &family{base: base, versions: map[string]int{}}
			groups[base] = f
		}
		n, _ := strconv.Atoi(s.Spec.Labels[labelVersion])
		f.members = append(f.members, s)
		f.versions[s.ID] = n
		if id := s.Spec.Labels[labelTwin]; id != "" {
			twins[id] = max(twins[id], n)
		}
	}
	out := make([]family, 0, len(groups))
	for _, base := range slices.Sorted(maps.Keys(groups)) {
		f := groups[base]
		top := -1
		for _, m := range f.members {
			// Le numéro propre passe avant celui du jumeau : c'est lui qui est à jour.
			if n := f.versions[m.ID]; n > top {
				top, f.latest = n, m
			}
		}
		for _, m := range f.members {
			f.versions[m.ID] = max(f.versions[m.ID], twins[m.ID])
		}
		out = append(out, *f)
	}
	return out
}

func (f family) top() int             { return f.versions[f.latest.ID] }
func (f family) stale(id string) bool { v, ok := f.versions[id]; return ok && v < f.top() }

func (f family) origin() (swarm.Secret, bool) {
	for _, m := range f.members {
		if m.Spec.Name == f.base {
			return m, true
		}
	}
	return swarm.Secret{}, false
}

func references(s swarm.Service) []*swarm.SecretReference {
	if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
		return c.Secrets
	}
	return nil
}

func (f family) outdated(services []swarm.Service) []string {
	out := []string{}
	for _, s := range services {
		if slices.ContainsFunc(references(s), func(r *swarm.SecretReference) bool { return f.stale(r.SecretID) }) {
			out = append(out, s.ID)
		}
	}
	return out
}

func (f family) sealed(services []swarm.Service) core.Sealed {
	first := f.members[0]
	for _, m := range f.members {
		if m.CreatedAt.Before(first.CreatedAt) {
			first = m
		}
	}
	origin, ok := f.origin()
	return core.Sealed{
		ID: f.latest.ID, Name: f.base, Stack: f.latest.Spec.Labels[labelStack],
		CreatedAt: first.CreatedAt, UpdatedAt: f.latest.CreatedAt,
		Outdated: f.outdated(services), Reverts: ok && f.stale(origin.ID),
	}
}

// find cherche par identifiant ou par nom d'origine.
func (r *Reader) find(ctx context.Context, key string) (family, error) {
	list, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return family{}, fmt.Errorf("lire les secrets : %w", err)
	}
	for _, f := range families(list.Items) {
		if _, ok := f.versions[key]; !ok && f.base != key {
			continue
		}
		if f.latest.Spec.Labels[labelStack] == ownStack || strings.HasPrefix(f.base, ownStack+"_") {
			return family{}, core.Refusal("Ce secret protège Nexora et ne se modifie pas ici.")
		}
		if f.latest.Spec.Driver != nil || f.latest.Spec.Templating != nil {
			return family{}, core.Refusal("Ce secret est fourni par un module externe. Modifiez-le à sa source.")
		}
		return f, nil
	}
	return family{}, core.ErrNotFound
}

func versionName(base string, n int) string {
	suffix := ".v" + strconv.Itoa(n)
	return base[:min(len(base), maxName-len(suffix))] + suffix
}

func (r *Reader) ReplaceSecret(ctx context.Context, id, _ string, value []byte, services []string) (core.SecretChange, error) {
	r.secrets.mu.Lock()
	defer r.secrets.mu.Unlock()
	f, err := r.find(ctx, id)
	if err != nil {
		return core.SecretChange{}, err
	}
	n := f.top() + 1
	labels := maps.Clone(f.latest.Spec.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	delete(labels, labelTwin)
	labels[labelSecret], labels[labelVersion] = f.base, strconv.Itoa(n)
	_, err = r.docker.SecretCreate(ctx, client.SecretCreateOptions{Spec: swarm.SecretSpec{
		Annotations: swarm.Annotations{Name: versionName(f.base, n), Labels: labels}, Data: value,
	}})
	if err != nil {
		return core.SecretChange{}, fmt.Errorf("créer la nouvelle valeur : %w", err)
	}
	r.secrets.pending[f.base] = value
	return r.relaunch(ctx, f.base, services)
}

func (r *Reader) ApplySecret(ctx context.Context, id string, services []string) (core.SecretChange, error) {
	r.secrets.mu.Lock()
	defer r.secrets.mu.Unlock()
	f, err := r.find(ctx, id)
	if err != nil {
		return core.SecretChange{}, err
	}
	return r.relaunch(ctx, f.base, services)
}

// relaunch donne la dernière valeur aux services choisis. Swarm les relance
// alors selon leur propre stratégie de mise à jour.
func (r *Reader) relaunch(ctx context.Context, base string, services []string) (core.SecretChange, error) {
	out := core.SecretChange{Relaunched: []string{}, Failed: []string{}}
	f, err := r.find(ctx, base)
	if err != nil {
		return out, err
	}
	for _, id := range services {
		changed, err := r.move(ctx, f, id)
		switch {
		case err != nil:
			slog.Error("relancer un service avec un nouveau secret", "service", id, "secret", base, "erreur", err)
			out.Failed = append(out.Failed, id)
		case changed:
			out.Relaunched = append(out.Relaunched, id)
		}
	}
	go r.settle(context.WithoutCancel(ctx), base, f.latest.ID)
	return out, nil
}

func (r *Reader) move(ctx context.Context, f family, id string) (bool, error) {
	for try := 0; ; try++ {
		res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
		if err != nil {
			return false, err
		}
		s, changed := res.Service, false
		for _, ref := range references(s) {
			if f.stale(ref.SecretID) {
				ref.SecretID, ref.SecretName, changed = f.latest.ID, f.latest.Spec.Name, true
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
			return true, nil
		}
		// Le service a changé entre la lecture et l'écriture : relire.
		if try == 3 || !strings.Contains(err.Error(), "out of sequence") {
			return false, err
		}
	}
}

// settle attend la fin des relances, puis retire les anciennes valeurs. Tant
// qu'un service peut revenir en arrière, l'ancienne valeur doit rester.
func (r *Reader) settle(ctx context.Context, base, latest string) {
	ctx, cancel := context.WithTimeout(ctx, settleLimit)
	defer cancel()
	for calm := 0; calm < 3; {
		select {
		case <-ctx.Done():
			return
		case <-time.After(settleEvery):
		}
		services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
		if err != nil {
			continue
		}
		busy := slices.ContainsFunc(services.Items, func(s swarm.Service) bool {
			uses := slices.ContainsFunc(references(s), func(ref *swarm.SecretReference) bool { return ref.SecretID == latest })
			return uses && s.UpdateStatus != nil && s.UpdateStatus.State != swarm.UpdateStateCompleted && s.UpdateStatus.State != ""
		})
		if calm++; busy {
			calm = 0
		}
	}
	r.secrets.mu.Lock()
	defer r.secrets.mu.Unlock()
	if err := r.clean(ctx, base, latest); err != nil {
		slog.Warn("retirer les anciennes valeurs d'un secret", "secret", base, "erreur", err)
	}
}

func (r *Reader) clean(ctx context.Context, base, latest string) error {
	f, err := r.find(ctx, base)
	if err != nil || f.latest.ID != latest {
		return err // une valeur plus récente a pris le relais
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return err
	}
	if len(f.outdated(services.Items)) > 0 {
		return nil
	}
	value, known := r.secrets.pending[base]
	origin, exists := f.origin()
	for _, m := range f.members {
		if !f.stale(m.ID) || (m.ID == origin.ID && !known) {
			continue
		}
		if _, err := r.docker.SecretRemove(ctx, m.ID, client.SecretRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
	}
	if !known || (exists && !f.stale(origin.ID)) {
		delete(r.secrets.pending, base)
		return nil
	}
	labels := maps.Clone(f.latest.Spec.Labels)
	delete(labels, labelSecret)
	delete(labels, labelVersion)
	twin, err := r.docker.SecretCreate(ctx, client.SecretCreateOptions{Spec: swarm.SecretSpec{
		Annotations: swarm.Annotations{Name: base, Labels: labels}, Data: value,
	}})
	if err != nil {
		return err
	}
	delete(r.secrets.pending, base)
	spec := f.latest.Spec
	spec.Labels = maps.Clone(spec.Labels)
	spec.Labels[labelTwin] = twin.ID
	_, err = r.docker.SecretUpdate(ctx, f.latest.ID, client.SecretUpdateOptions{Version: f.latest.Version, Spec: spec})
	return err
}
