package swarm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

var _ core.Writer = (*Reader)(nil)

func (r *Reader) Definition(ctx context.Context, id string) (core.Definition, error) {
	s, err := r.editable(ctx, id)
	if err != nil {
		return core.Definition{}, err
	}
	text, _, _, err := r.written(ctx, s)
	return core.Definition{Text: text, Version: s.Version.Index, Masked: strings.Contains(text, masked)}, err
}

func (r *Reader) editable(ctx context.Context, id string) (swarm.Service, error) {
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return swarm.Service{}, core.ErrNotFound
	}
	if err == nil && isOwn(res.Service.Spec.Name, res.Service.Spec.Labels) {
		err = errOwn
	}
	return res.Service, err
}

func (r *Reader) written(ctx context.Context, s swarm.Service) (string, []network.Summary, names, error) {
	n, err := r.names(ctx)
	if err != nil {
		return "", nil, n, err
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return "", nil, n, err
	}
	text, err := stackYAML(s.Spec.Labels[labelStack], []swarm.Service{s}, networks.Items, n, true)
	return string(text), networks.Items, n, err
}

func (r *Reader) Redefine(ctx context.Context, id string, o core.DefinitionOrder) (core.DefinitionPlan, error) {
	out := core.DefinitionPlan{Notes: []string{}}
	r.ops.Lock()
	defer r.ops.Unlock()
	s, err := r.editable(ctx, id)
	if err != nil {
		return out, err
	}
	if s.Version.Index != o.Version {
		return out, core.Refusal("Ce service a changé depuis l'ouverture de sa définition. Rouvrez-la pour partir de ses réglages actuels.")
	}
	text, networks, n, err := r.written(ctx, s)
	if err != nil {
		return out, err
	}
	next, notes, err := rewrite(ctx, s.Spec, n, text, o.Text)
	if err != nil {
		return out, err
	}
	for _, x := range next.TaskTemplate.Networks {
		known := func(w network.Summary) bool { return w.Scope == "swarm" && (w.ID == x.Target || w.Name == x.Target) }
		if x.Target != "host" && !slices.ContainsFunc(networks, known) {
			return out, core.Refusal("Le réseau " + x.Target + " n'existe pas. Créez-le depuis la page Réseaux.")
		}
	}
	if err := resolve(&next, n, r.finder(ctx, "")); err != nil {
		return out, err
	}
	d := draftOf(swarm.Service{Spec: next}, n.secrets)
	if err := d.Check(); err != nil {
		return out, err
	}
	out.Image, out.Notes = d.Image, notes
	out.Changed = !alike(s.Spec, next, n)
	out.Restarts = !alike(s.Spec.TaskTemplate, next.TaskTemplate, n)
	out.Relaunch = relaunchOf(next, r.imageHealth(ctx, next))
	if next.UpdateConfig == nil || next.UpdateConfig.Order != swarm.UpdateOrderStartFirst {
		out.Relaunch = core.RelaunchPlan{Mode: core.RelaunchCut, Reason: "Swarm arrête l'ancienne copie avant de lancer la nouvelle."}
	}
	if !o.Apply || !out.Changed {
		return out, nil
	}
	opts := client.ServiceUpdateOptions{Version: s.Version, Spec: next, EncodedRegistryAuth: encodeAuth(o.Auth)}
	if opts.EncodedRegistryAuth == "" {
		opts.RegistryAuthFrom = swarm.RegistryAuthFromSpec
	}
	opts.QueryRegistry = next.TaskTemplate.ContainerSpec.Image != s.Spec.TaskTemplate.ContainerSpec.Image
	if _, err := r.docker.ServiceUpdate(ctx, id, opts); err != nil {
		return out, explain(err)
	}
	r.remember(ctx, s.Spec, next)
	return out, nil
}

// rewrite reporte sur le service la différence entre deux textes. Ce que le
// format Compose ne sait pas dire n'est dans aucun des deux : il reste en place.
func rewrite(ctx context.Context, live swarm.ServiceSpec, n names, before, after string) (swarm.ServiceSpec, []string, error) {
	stack := live.Labels[labelStack]
	read := func(text string) (swarm.ServiceSpec, []string, error) {
		// Un service sans stack reçoit un nom provisoire, le même des deux côtés.
		p, err := parseStack(ctx, core.ImportOrder{Stack: cmp.Or(stack, "nexora-edition"), Text: text})
		switch {
		case err != nil:
			return swarm.ServiceSpec{}, nil, err
		case len(p.refused) > 0:
			return swarm.ServiceSpec{}, nil, core.Refusal(strings.Join(p.refused, " "))
		case len(p.needs) > 0:
			return swarm.ServiceSpec{}, nil, core.Refusal("« " + p.needs[0].Name + " » n'a pas de valeur. Pour écrire un « $ », doublez-le.")
		case len(p.specs) != 1:
			return swarm.ServiceSpec{}, nil, core.Refusal("La définition doit décrire ce service, et lui seul.")
		}
		notes := []string{}
		for _, list := range p.notes {
			notes = append(notes, list...)
		}
		return p.specs[0], notes, nil
	}
	a, _, err := read(before)
	if err != nil {
		return live, nil, err
	}
	b, notes, err := read(after)
	if err != nil {
		return live, nil, err
	}
	if a.Name != b.Name {
		return live, nil, core.Refusal("Swarm ne sait pas renommer un service.")
	}
	// Le texte trie ses lignes : les remettre dans l'ordre du service avant de comparer.
	align(&a, live, n)
	align(&b, a, names{})
	var next swarm.ServiceSpec
	raw, err := json.Marshal(graft(tree(live), tree(a), tree(b)))
	if err != nil {
		return live, nil, err
	}
	if err := json.Unmarshal(raw, &next); err != nil {
		return live, nil, err
	}
	if bytes.Contains(raw, []byte(masked)) && !bytes.Contains(jsonOf(live), []byte(masked)) {
		return live, nil, core.Refusal("Une ligne modifiée contient « " + masked + " ». Écrivez sa vraie valeur, ou remettez la ligne comme elle était.")
	}
	return next, notes, nil
}

func jsonOf(v any) []byte { out, _ := json.Marshal(v); return out }

func tree(v any) any {
	d := json.NewDecoder(bytes.NewReader(jsonOf(v)))
	d.UseNumber() // les tailles en octets gardent tous leurs chiffres
	var out any
	_ = d.Decode(&out)
	return out
}

// graft applique à live ce qui change de a à b.
func graft(live, a, b any) any {
	if reflect.DeepEqual(a, b) {
		return live
	}
	am, aIsMap := a.(map[string]any)
	bm, bIsMap := b.(map[string]any)
	lm, lIsMap := live.(map[string]any)
	if (aIsMap || a == nil) && bIsMap && (lIsMap || live == nil) {
		out := map[string]any{}
		for k, v := range lm {
			out[k] = v
		}
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		for k := range keys {
			if x := graft(lm[k], am[k], bm[k]); x == nil {
				delete(out, k)
			} else {
				out[k] = x
			}
		}
		return out
	}
	al, _ := a.([]any)
	bl, bIsList := b.([]any)
	ll, _ := live.([]any)
	if bIsList && len(al) == len(ll) {
		out := []any{}
		for _, x := range bl {
			// Une ligne inchangée garde sa forme d'origine, valeur masquée comprise.
			if i := slices.IndexFunc(al, func(y any) bool { return reflect.DeepEqual(x, y) }); i >= 0 {
				x = ll[i]
			}
			out = append(out, x)
		}
		return out
	}
	return b
}
