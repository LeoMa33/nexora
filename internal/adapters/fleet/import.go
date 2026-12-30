package fleet

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// PlanImport décrit un fichier Compose dans l'orchestrateur choisi.
func (f *Fleet) PlanImport(ctx context.Context, o core.ImportOrder) (core.ImportPlan, error) {
	if o.Orchestrator != core.KindKubernetes {
		return f.Reader.PlanImport(ctx, o)
	}
	_, plan, err := f.sketch(ctx, o)
	return plan, err
}

func (f *Fleet) sketch(ctx context.Context, o core.ImportOrder) (transfer, core.ImportPlan, error) {
	plan := core.ImportPlan{Stack: o.Stack, Services: []core.ImportService{}, Networks: []string{}, Secrets: []string{}, Configs: []string{},
		Left: []string{}, Needs: []core.Need{}, Refused: []string{}}
	if err := core.ValidSpace(o.Stack); err != nil {
		return transfer{}, plan, err
	}
	if core.Reserved(o.Stack) {
		return transfer{}, plan, core.Refusal("Ce nom est réservé à Nexora.")
	}
	s, err := f.Reader.Sketch(ctx, o, o.Near)
	plan.Needs = append(plan.Needs, s.Needs...)
	plan.Refused = append(plan.Refused, s.Refused...)
	if err != nil || len(plan.Needs) > 0 {
		return transfer{}, plan, err
	}
	t := transfer{order: core.MoveOrder{Space: o.Stack, Links: s.Links, Names: s.Names, Public: true, Auths: o.Auths}}
	t.plan.Refused = plan.Refused
	if err := f.draw(ctx, &t, s.Services); err != nil {
		return t, plan, err
	}
	bench, err := f.kube.Bench(o.Stack, "")
	if err != nil {
		return t, plan, err
	}
	taken, err := bench.Taken(ctx, t.names(), t.addresses(), t.plan.Secrets, t.plan.Configs, t.claims())
	if err != nil {
		return t, plan, err
	}
	plan.Refused = append(t.plan.Refused, taken...)
	plan.Secrets, plan.Configs = append(plan.Secrets, t.plan.Secrets...), append(plan.Configs, t.plan.Configs...)
	for i, p := range t.parts {
		plan.Services = append(plan.Services, planned(p, t.plan.Services[i].Notes, s.Unread[p.from.ID], t.plan.Passages))
	}
	raw, err := json.Marshal([]any{plan, t.plan.Passages, drafts(t.parts), contents(t.secrets), contents(t.configs)})
	sum := sha256.Sum256(raw)
	plan.Print = hex.EncodeToString(sum[:])
	return t, plan, err
}

// planned décrit un service à créer, sans les valeurs sensibles.
func planned(p part, notes []string, unread string, passages []core.MoveCall) core.ImportService {
	d := p.draft
	d.Env = slices.Clone(d.Env)
	d.Command, d.Networks = append([]string{}, d.Command...), append([]string{}, d.Networks...)
	for i, e := range d.Env {
		d.Env[i] = core.ParseEnv(e.Name + "=" + e.Value)
	}
	out := core.ImportService{Name: d.Name, Draft: d, Kept: []core.Lost{}, Notes: slices.Clone(notes), Changed: true, Relaunch: core.RelaunchPlan{Mode: core.RelaunchCut}}
	open := []string{}
	for _, x := range p.from.Published {
		open = append(open, strconv.Itoa(x.Published))
	}
	if len(open) > 0 {
		out.Notes = append(out.Notes, "Port "+strings.Join(open, ", ")+" : il n'est pas ouvert à Internet. Reliez un domaine à ce service, ou ouvrez le port depuis sa fiche.")
	}
	for _, c := range passages {
		if c.From == p.from.Short {
			out.Notes = append(out.Notes, fmt.Sprintf("%s reste sur Docker. Un passage le rend joignable à « %s:%d ».", c.To, c.Host, c.Port))
		}
	}
	for _, m := range d.Mounts {
		if m.Type == "volume" {
			out.Notes = append(out.Notes, "Le volume "+m.Source+" commence vide. Pour reprendre les données d'une stack Swarm, utilisez « Passer à Kubernetes » sur cette stack.")
			break
		}
	}
	if unread != "" {
		text := "Son image n'a pas pu être vérifiée : " + unread
		if len(d.Ports) == 0 {
			text += " Nexora ne connaît pas ses ports : ajoutez « expose » dans le fichier si un autre service l'appelle."
		}
		out.Notes = append(out.Notes, text)
	}
	return out
}

func drafts(list []part) (out []core.Draft) {
	for _, p := range list {
		out = append(out, p.draft)
	}
	return out
}

func contents(list []item) (out [][]byte) {
	for _, x := range list {
		out = append(out, x.data)
	}
	return out
}

func (t *transfer) names() []string {
	out := []string{}
	for _, p := range t.parts {
		out = append(out, p.draft.Name)
	}
	return out
}

func (t *transfer) addresses() []string {
	out := []string{}
	for _, p := range t.parts {
		if len(p.draft.Ports) > 0 {
			out = append(out, p.draft.Name)
		}
	}
	for _, c := range t.calls {
		out = append(out, c.name)
	}
	return out
}

func (t *transfer) claims() []string {
	out := []string{}
	for _, v := range t.plan.Volumes {
		out = append(out, v.To)
	}
	return out
}

// Import déploie un fichier dont l'aperçu a été confirmé. Dans Kubernetes, tout
// est créé, ou rien.
func (f *Fleet) Import(ctx context.Context, o core.ImportOrder) (core.ImportResult, error) {
	if o.Orchestrator != core.KindKubernetes {
		return f.Reader.Import(ctx, o)
	}
	out := core.ImportResult{Done: []string{}, Failed: []string{}}
	t, plan, err := f.sketch(ctx, o)
	switch {
	case err != nil:
		return out, err
	case len(plan.Refused) > 0:
		return out, core.Refusal(strings.Join(plan.Refused, " "))
	case len(plan.Needs) > 0:
		return out, core.Refusal("Il manque encore des informations pour importer ce fichier.")
	case len(plan.Services) == 0:
		return out, core.Refusal("Ce fichier ne contient aucun service.")
	case o.Print != plan.Print:
		return out, core.Refusal("L'espace ou une image a changé depuis l'aperçu. Vérifiez-le de nouveau avant de confirmer.")
	}
	id := strconv.FormatInt(time.Now().UnixMilli(), 36)
	b, err := f.kube.Bench(o.Stack, id)
	if err != nil {
		return out, err
	}
	fresh, err := b.Open(ctx)
	if err != nil {
		return out, err
	}
	j := &job{f: f, b: b, silent: true, m: core.Move{ID: id, Space: o.Stack, Fresh: fresh, Volumes: t.plan.Volumes, Passages: []core.MovePassage{}}}
	for _, p := range t.parts {
		j.m.Services = append(j.m.Services, core.MoveService{From: p.from.ID, Name: p.from.Name, As: p.draft.Name, Replicas: p.from.Replicas})
	}
	secrets := map[string][]byte{}
	for _, s := range t.secrets {
		secrets[s.id] = s.data
	}
	err = j.lay(ctx, t, secrets, b.Reserve)
	for _, s := range j.m.Services {
		if err == nil {
			err = b.Scale(ctx, s.As, s.Replicas)
		}
	}
	if err != nil {
		if cerr := j.clear(context.WithoutCancel(ctx)); cerr != nil {
			err = core.Refusal(err.Error() + " Une partie n'a pas pu être retirée : " + cerr.Error())
		}
		return out, err
	}
	for _, s := range j.m.Services {
		out.Done = append(out.Done, s.As)
	}
	slices.SortFunc(out.Done, cmp.Compare)
	return out, nil
}
