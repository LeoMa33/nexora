package swarm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

var _ core.Importer = (*Reader)(nil)

// deployment est un import prêt à partir.
type deployment struct {
	plan     core.ImportPlan
	parsed   parsedStack
	specs    []swarm.ServiceSpec
	existing map[string]swarm.Service
	yielded  map[string][]string // réglages de Nexora que le fichier remplace
}

func (r *Reader) PlanImport(ctx context.Context, o core.ImportOrder) (core.ImportPlan, error) {
	d, err := r.prepare(ctx, o)
	return d.plan, err
}

func (r *Reader) prepare(ctx context.Context, o core.ImportOrder) (deployment, error) {
	out := deployment{existing: map[string]swarm.Service{}, yielded: map[string][]string{}, plan: core.ImportPlan{
		Stack: o.Stack, Services: []core.ImportService{}, Networks: []string{}, Secrets: []string{}, Configs: []string{},
		Left: []string{}, Needs: []core.Need{}, Refused: []string{},
	}}
	if !safeStack.MatchString(o.Stack) || strings.Contains(o.Stack, ".") {
		return out, core.Refusal("Le nom d'une stack contient des lettres sans accent, des chiffres et des tirets.")
	}
	if core.Reserved(o.Stack) {
		return out, core.Refusal("Ce nom est réservé à Nexora.")
	}
	parsed, err := parseStack(ctx, o)
	if err != nil {
		return out, err
	}
	out.parsed = parsed
	plan := &out.plan
	plan.Needs = append(plan.Needs, parsed.needs...)
	plan.Refused = append(plan.Refused, parsed.refused...)

	n, err := r.names(ctx)
	if err != nil {
		return out, err
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return out, err
	}
	for _, s := range services.Items {
		out.existing[s.Spec.Name] = s
	}
	if err := r.planNetworks(ctx, &out); err != nil {
		return out, err
	}
	if err := r.planFiles(ctx, &out); err != nil {
		return out, err
	}
	versions := []uint64{}
	for _, spec := range parsed.specs {
		short := strings.TrimPrefix(spec.Name, o.Stack+"_")
		item := core.ImportService{Name: spec.Name, Kept: []core.Lost{}, Notes: append([]string{}, parsed.notes[short]...)}
		old, exists := out.existing[spec.Name]
		switch {
		case exists && old.Spec.Labels[labelStack] != o.Stack:
			plan.Refused = append(plan.Refused, spec.Name+" : un service hors de cette stack porte déjà ce nom.")
			continue
		case exists && (old.Spec.Mode.Replicated == nil) != (spec.Mode.Replicated == nil):
			plan.Refused = append(plan.Refused, spec.Name+" : Swarm ne sait pas passer d'un nombre de répliques à « global », ni l'inverse. Supprimez d'abord le service.")
			continue
		case exists:
			item.ID = old.ID
			versions = append(versions, old.Version.Index)
			before := draftOf(old, n.secrets)
			for i, id := range before.Networks {
				if name := n.networks[id]; name != "" {
					before.Networks[i] = name
				}
			}
			item.Before = &before
			carry(&spec, old.Spec)
			if item.Kept, out.yielded[spec.Name], err = r.keepChanges(&spec, n); err != nil {
				return out, err
			}
			align(&spec, old.Spec, n)
			item.Notes = append(item.Notes, hiddenChanges(old.Spec, spec)...)
		}
		if spec.UpdateConfig == nil {
			svc := swarm.Service{Spec: spec}
			r.soften(ctx, &svc, false)
			spec = svc.Spec
		}
		item.Relaunch = relaunchOf(spec, r.imageHealth(ctx, spec))
		item.Draft = draftOf(swarm.Service{Spec: spec}, nil)
		if err := item.Draft.Check(); err != nil && item.Draft.Image != "" {
			plan.Refused = append(plan.Refused, spec.Name+" : "+err.Error())
		}
		item.Changed = !exists || !alike(old.Spec, spec, n)
		item.Restarts = exists && !alike(old.Spec.TaskTemplate, spec.TaskTemplate, n)
		plan.Services = append(plan.Services, item)
		out.specs = append(out.specs, spec)
	}
	for _, s := range services.Items {
		if s.Spec.Labels[labelStack] == o.Stack && !slices.ContainsFunc(parsed.specs, func(x swarm.ServiceSpec) bool { return x.Name == s.Spec.Name }) {
			plan.Left = append(plan.Left, s.Spec.Name)
		}
	}
	slices.Sort(plan.Left)
	print, err := json.Marshal([]any{out.specs, versions, plan.Networks, plan.Secrets, plan.Configs})
	sum := sha256.Sum256(print)
	plan.Print = hex.EncodeToString(sum[:])
	return out, err
}

// carry garde ce que le fichier ne peut pas dire : l'empreinte d'une image
// inchangée et le compteur de relances.
func carry(spec *swarm.ServiceSpec, old swarm.ServiceSpec) {
	spec.TaskTemplate.ForceUpdate = old.TaskTemplate.ForceUpdate
	if v, ok := old.Labels[labelManaged]; ok {
		spec.Labels[labelManaged] = v
	}
	a, b := spec.TaskTemplate.ContainerSpec, old.TaskTemplate.ContainerSpec
	if a == nil || b == nil {
		return
	}
	if tag, _, _ := strings.Cut(b.Image, "@"); tag == a.Image {
		a.Image = b.Image
		if p := old.TaskTemplate.Placement; p != nil && spec.TaskTemplate.Placement != nil {
			spec.TaskTemplate.Placement.Platforms = p.Platforms
		}
	}
}

// align reprend l'ordre et les valeurs implicites du service en place. Swarm
// relance un service pour une simple différence d'ordre.
func align(spec *swarm.ServiceSpec, old swarm.ServiceSpec, n names) {
	t, was := &spec.TaskTemplate, old.TaskTemplate
	if p := t.RestartPolicy; was.RestartPolicy == nil && p != nil && p.Condition == swarm.RestartPolicyConditionAny &&
		p.Delay == nil && p.Window == nil && (p.MaxAttempts == nil || *p.MaxAttempts == 0) {
		t.RestartPolicy = nil
	}
	reorder(t.Networks, was.Networks, func(a swarm.NetworkAttachmentConfig) string {
		if name := n.networks[a.Target]; name != "" {
			return name
		}
		return a.Target
	})
	a, b := t.ContainerSpec, was.ContainerSpec
	if a == nil || b == nil {
		return
	}
	reorder(a.Env, b.Env, func(e string) string { name, _, _ := strings.Cut(e, "="); return name })
	reorder(a.Mounts, b.Mounts, func(m mount.Mount) string { return m.Target })
	reorder(a.Secrets, b.Secrets, func(s *swarm.SecretReference) string {
		if s.File == nil {
			return s.SecretName
		}
		return s.File.Name
	})
	reorder(a.Configs, b.Configs, func(c *swarm.ConfigReference) string {
		if c.File == nil {
			return c.ConfigName
		}
		return c.File.Name
	})
}

// reorder range list comme like. Ce qui est nouveau reste à la fin.
func reorder[T any](list, like []T, key func(T) string) {
	at := map[string]int{}
	for i, x := range like {
		at[key(x)] = i + 1
	}
	rank := func(x T) int {
		if i := at[key(x)]; i > 0 {
			return i
		}
		return len(like) + 1
	}
	slices.SortStableFunc(list, func(a, b T) int { return rank(a) - rank(b) })
}

// alike compare comme Swarm : une valeur absente vaut une valeur vide. Les
// identifiants de Docker sont remplacés par les noms qu'emploie le fichier.
func alike(a, b any, n names) bool {
	return reflect.DeepEqual(plain(a, n), plain(b, n))
}

func plain(v any, n names) any {
	raw, err := json.Marshal(v)
	var out any
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return prune(out, n)
}

func prune(v any, n names) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if k == "SecretID" || k == "ConfigID" || (k == "Runtime" && x == "container") || (k == "Isolation" && x == "default") {
				continue
			}
			if x = prune(x, n); x != nil {
				out[k] = x
			}
		}
		if len(out) > 0 {
			return out
		}
	case []any:
		out := []any{}
		for _, x := range v {
			out = append(out, prune(x, n))
		}
		if len(out) > 0 {
			return out
		}
	case string:
		if name := n.networks[v]; name != "" {
			return name
		}
		if v != "" {
			return v
		}
	case float64:
		if v != 0 {
			return v
		}
	case bool:
		if v {
			return v
		}
	}
	return nil
}

// keepChanges remet par-dessus le fichier ce qui a été changé dans Nexora. Un
// réglage que le fichier a lui aussi changé garde la valeur du fichier.
func (r *Reader) keepChanges(spec *swarm.ServiceSpec, n names) (kept []core.Lost, yielded []string, err error) {
	kept = []core.Lost{}
	key := recordKey(spec.Name, false)
	c, ok := r.memory.get(key)
	if !ok {
		return kept, nil, nil
	}
	for _, l := range r.memory.lost(key, func() facets { return facetsOf(*spec, n) }) {
		if l.Conflict {
			yielded = append(yielded, l.Key)
			continue
		}
		if err := put(spec, l.Key, c.Changes[l.Key].After, n, byName); err != nil {
			return kept, nil, err
		}
		kept = append(kept, l)
	}
	return kept, yielded, nil
}

// hiddenChanges signale une valeur masquée qui change : l'aperçu ne peut pas
// la montrer.
func hiddenChanges(old, spec swarm.ServiceSpec) []string {
	var out []string
	a, b := facetsOf(old, names{}), facetsOf(spec, names{})
	for _, k := range keysOf(a, b) {
		if (strings.HasPrefix(k, inEnv) || k == keyCommand) && a[k] != nil && b[k] != nil && string(a[k]) != string(b[k]) {
			if _, hidden := describe(k, b[k]); hidden {
				name := "La valeur masquée de " + strings.TrimPrefix(k, inEnv)
				if k == keyCommand {
					name = "La commande, masquée,"
				}
				out = append(out, name+" change.")
			}
		}
	}
	return out
}

func (r *Reader) planNetworks(ctx context.Context, d *deployment) error {
	list, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	for _, w := range d.parsed.networks {
		i := slices.IndexFunc(list.Items, func(n network.Summary) bool { return n.Name == w.name })
		switch {
		case core.Reserved(w.name):
			d.plan.Refused = append(d.plan.Refused, "Le réseau "+w.name+" fait marcher Nexora.")
		case i >= 0 && list.Items[i].Scope != "swarm":
			d.plan.Refused = append(d.plan.Refused, "Le réseau "+w.name+" n'existe que sur un serveur. Swarm a besoin d'un réseau « overlay ».")
		case i < 0 && w.external:
			d.plan.Refused = append(d.plan.Refused, "Le réseau "+w.name+" est déclaré « external » mais n'existe pas. Créez-le depuis la page Réseaux.")
		case i < 0:
			d.plan.Networks = append(d.plan.Networks, w.name)
		}
	}
	return nil
}

func (r *Reader) planFiles(ctx context.Context, d *deployment) error {
	secrets, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return err
	}
	known := families(secrets.Items)
	missing := func(w wantedFile, list *[]string) {
		if w.content == "" {
			d.plan.Needs = append(d.plan.Needs, w.need)
		} else {
			*list = append(*list, w.name)
		}
	}
	for _, w := range d.parsed.secrets {
		if core.Reserved(w.name) {
			d.plan.Refused = append(d.plan.Refused, "Le secret "+w.name+" protège Nexora.")
		} else if !slices.ContainsFunc(known, func(f family) bool { return f.base == w.name }) {
			missing(w, &d.plan.Secrets)
		}
	}
	configs, err := r.docker.ConfigList(ctx, client.ConfigListOptions{})
	if err != nil {
		return err
	}
	for i, w := range d.parsed.configs {
		at := slices.IndexFunc(configs.Items, func(c swarm.Config) bool { return c.Spec.Name == w.name })
		if at < 0 {
			missing(w, &d.plan.Configs)
			continue
		}
		if w.content == "" || string(configs.Items[at].Spec.Data) == w.content {
			continue
		}
		// Swarm ne modifie pas un fichier : le nouveau contenu prend un nouveau nom.
		sum := sha256.Sum256([]byte(w.content))
		next := w.name[:min(len(w.name), 55)] + "." + hex.EncodeToString(sum[:4])
		for _, s := range d.parsed.specs {
			for _, c := range s.TaskTemplate.ContainerSpec.Configs {
				if c.ConfigName == w.name {
					c.ConfigName = next
				}
			}
		}
		d.parsed.configs[i].name = next
		if !slices.ContainsFunc(configs.Items, func(c swarm.Config) bool { return c.Spec.Name == next }) {
			d.plan.Configs = append(d.plan.Configs, next)
		}
	}
	return nil
}

// Import déploie un fichier dont l'aperçu a été confirmé.
func (r *Reader) Import(ctx context.Context, o core.ImportOrder) (core.ImportResult, error) {
	out := core.ImportResult{Done: []string{}, Failed: []string{}}
	r.ops.Lock()
	defer r.ops.Unlock()
	d, err := r.prepare(ctx, o)
	if err != nil {
		return out, err
	}
	switch {
	case len(d.plan.Refused) > 0:
		return out, core.Refusal(strings.Join(d.plan.Refused, " "))
	case len(d.plan.Needs) > 0:
		return out, core.Refusal("Il manque encore des informations pour importer ce fichier.")
	case len(d.specs) == 0:
		return out, core.Refusal("Ce fichier ne contient aucun service.")
	case o.Print != d.plan.Print:
		return out, core.Refusal("La stack a changé depuis l'aperçu. Vérifiez-la de nouveau avant de confirmer.")
	}
	made := &undo{r: r}
	if err := r.createParts(ctx, o.Stack, d, made); err != nil {
		made.run(context.WithoutCancel(ctx))
		return out, err
	}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, spec := range d.specs {
		wg.Go(func() {
			err := r.launch(ctx, o, spec, d)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				slog.Error("déployer un service", "service", spec.Name, "erreur", err)
				out.Failed = append(out.Failed, fmt.Sprintf("%s : %s", spec.Name, explain(err)))
				return
			}
			out.Done = append(out.Done, spec.Name)
		})
	}
	wg.Wait()
	slices.Sort(out.Done)
	slices.Sort(out.Failed)
	if len(out.Done) == 0 {
		made.run(context.WithoutCancel(ctx))
	}
	return out, nil
}

func (r *Reader) launch(ctx context.Context, o core.ImportOrder, spec swarm.ServiceSpec, d deployment) error {
	if err := resolve(&spec, names{}, r.finder(ctx, o.Stack)); err != nil {
		return err
	}
	tag, digest, _ := strings.Cut(spec.TaskTemplate.ContainerSpec.Image, "@")
	auth := encodeAuth(o.Auths[tag])
	old, exists := d.existing[spec.Name]
	if !exists {
		_, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, EncodedRegistryAuth: auth, QueryRegistry: digest == ""})
		if err == nil {
			r.remember(ctx, spec, spec)
		}
		return err
	}
	opts := client.ServiceUpdateOptions{Version: old.Version, Spec: spec, EncodedRegistryAuth: auth, QueryRegistry: digest == ""}
	if auth == "" {
		opts.RegistryAuthFrom = swarm.RegistryAuthFromSpec
	}
	if _, err := r.docker.ServiceUpdate(ctx, old.ID, opts); err != nil {
		return err
	}
	r.memory.forget(recordKey(spec.Name, false), append([]string{}, d.yielded[spec.Name]...))
	r.remember(ctx, spec, spec)
	return nil
}

func (r *Reader) createParts(ctx context.Context, stack string, d deployment, made *undo) error {
	for _, w := range d.parsed.networks {
		if !slices.Contains(d.plan.Networks, w.name) {
			continue
		}
		opts := client.NetworkCreateOptions{Driver: "overlay", Attachable: w.opts.Attachable, Internal: w.opts.Internal, Labels: merge(w.opts.Labels, map[string]string{labelStack: stack})}
		if w.opts.Driver == "overlay" {
			opts.Options = w.opts.DriverOpts
		}
		res, err := r.docker.NetworkCreate(ctx, w.name, opts)
		if err != nil {
			return explain(err)
		}
		made.network = append(made.network, res.ID)
	}
	for _, w := range d.parsed.secrets {
		if slices.Contains(d.plan.Secrets, w.name) {
			id, err := r.newSecret(ctx, w.name, stack, []byte(w.content))
			if err != nil {
				return err
			}
			made.secrets = append(made.secrets, id)
		}
	}
	for _, w := range d.parsed.configs {
		if slices.Contains(d.plan.Configs, w.name) {
			res, err := r.docker.ConfigCreate(ctx, client.ConfigCreateOptions{Spec: swarm.ConfigSpec{Annotations: swarm.Annotations{Name: w.name, Labels: ownedBy(stack)}, Data: []byte(w.content)}})
			if err != nil {
				return explain(err)
			}
			made.configs = append(made.configs, res.ID)
		}
	}
	return nil
}
