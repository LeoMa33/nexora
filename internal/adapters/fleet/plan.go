package fleet

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/mirror"
)

// transfer est un passage prêt à partir : tout y a déjà son nom d'arrivée.
type transfer struct {
	order   core.MoveOrder
	plan    core.MovePlan
	parts   []part
	secrets []item
	configs []item
	calls   []call
}

type part struct {
	from   core.Blueprint
	draft  core.Draft
	probed bool
}

// item est un secret ou un fichier, avec son nom dans Kubernetes.
type item struct {
	id, name, to string
	data         []byte
}

// call est un nom à donner, dans l'espace, à un service qui reste sur Docker.
type call struct {
	from, to, name string
	port           int
}

const entry = "valeur" // nom de l'entrée d'un secret qui n'en avait pas

func (f *Fleet) PlanMove(ctx context.Context, o core.MoveOrder) (core.MovePlan, error) {
	if o.To == core.KindSwarm {
		return f.Reader.PlanRaise(ctx, o)
	}
	t, err := f.prepare(ctx, o)
	return t.plan, err
}

func (f *Fleet) prepare(ctx context.Context, o core.MoveOrder) (transfer, error) {
	t := transfer{order: o, plan: core.MovePlan{
		Space: o.Space, Services: []core.MoveItem{}, Volumes: []core.MoveVolume{}, Secrets: []string{}, Configs: []string{},
		Passages: []core.MoveCall{}, Left: []core.MoveCall{}, Domains: []string{}, Turns: []core.MovedTurn{}, Closed: []int{}, Refused: []string{},
		Networks: []string{}, Joined: []string{}, Loose: []string{},
	}}
	if err := core.ValidSpace(o.Space); err != nil {
		return t, err
	}
	if core.Reserved(o.Space) {
		return t, core.Refusal("Ce nom est réservé à Nexora.")
	}
	list, err := f.Reader.Blueprints(ctx, o.Services)
	if err != nil {
		return t, err
	}
	slices.SortFunc(list, func(a, b core.Blueprint) int { return cmp.Compare(a.Name, b.Name) })
	if err := f.draw(ctx, &t, list); err != nil {
		return t, err
	}
	if err := f.weigh(ctx, &t, list); err != nil {
		return t, err
	}
	bench, err := f.kube.Bench(o.Space, "")
	if err != nil {
		return t, err
	}
	taken, err := bench.Taken(ctx, t.names(), t.addresses(), t.plan.Secrets, t.plan.Configs, t.claims())
	if err != nil {
		return t, err
	}
	t.plan.Refused = append(t.plan.Refused, taken...)
	prints := []string{}
	for _, p := range t.parts {
		prints = append(prints, p.from.Print)
	}
	// Les volumes grossissent sans arrêt : leur taille ne change pas l'accord donné.
	seen := t.plan
	seen.Volumes = slices.Clone(seen.Volumes)
	for i := range seen.Volumes {
		seen.Volumes[i].Bytes = 0
	}
	raw, err := json.Marshal([]any{seen, prints})
	sum := sha256.Sum256(raw)
	t.plan.Print = hex.EncodeToString(sum[:])
	for _, p := range t.parts {
		if len(p.from.Loose) > 0 {
			t.plan.Loose = append(t.plan.Loose, core.LooseText(p.from.Name, p.from.Loose))
		}
	}
	return t, err
}

// draw donne à chaque service sa forme dans Kubernetes.
func (f *Fleet) draw(ctx context.Context, t *transfer, list []core.Blueprint) error {
	plan, o := &t.plan, t.order
	refuse := func(format string, args ...any) { plan.Refused = append(plan.Refused, fmt.Sprintf(format, args...)) }
	moved := map[string]string{} // identifiant vers nom d'arrivée
	for _, b := range list {
		name := core.KubeSlug(b.Short)
		for _, taken := range moved {
			if taken == name {
				name = core.KubeSlug(b.Name)
			}
		}
		moved[b.ID] = name
	}
	t.secrets, t.configs = files(list, func(b core.Blueprint) []core.BlueFile { return b.Secrets }), files(list, func(b core.Blueprint) []core.BlueFile { return b.Configs })
	for _, x := range t.secrets {
		plan.Secrets = append(plan.Secrets, x.to)
	}
	for _, x := range t.configs {
		plan.Configs = append(plan.Configs, x.to)
	}
	claims := map[string]string{} // source vers volume d'arrivée
	for i := range list {
		b := &list[i]
		for _, m := range b.Mounts {
			if m.Type == "tmpfs" || m.Shared || claims[m.Source] != "" {
				continue
			}
			name := core.KubeSlug(strings.TrimPrefix(m.Source, b.Stack+"_"))
			if m.Type == "bind" {
				name = core.KubeSlug(path.Base(m.Source))
			}
			if swarm.Anonymous(m.Source) {
				name = core.KubeSlug(b.Short + "-" + path.Base(m.Target))
			}
			for n := 2; slices.ContainsFunc(plan.Volumes, func(v core.MoveVolume) bool { return v.To == name }); n++ {
				name = strings.TrimSuffix(name, "-"+strconv.Itoa(n-1)) + "-" + strconv.Itoa(n)
			}
			claims[m.Source] = name
			plan.Volumes = append(plan.Volumes, core.MoveVolume{From: m.Source, Folder: m.Type == "bind", To: name})
		}
	}
	sharp := map[string][]int{} // ports dont on sait qu'un autre service les appelle
	called := map[string]bool{}
	for _, l := range o.Links {
		called[l.To] = true
		_, out := moved[l.From]
		to, in := moved[l.To]
		routed := len(l.Entries) > 0
		switch {
		case out && routed:
			if !slices.ContainsFunc(o.Proxies, func(p core.MoveProxy) bool { return p.Service == l.From }) {
				refuse("%s : Nexora ne sait pas corriger les adresses de ce reverse proxy pour Kubernetes.", o.Names[l.From])
			}
		case out && !in && slices.Contains(npmBases, l.Via) && slices.ContainsFunc(o.Proxies, func(p core.MoveProxy) bool { return p.Service == l.From }):
			refuse("%s range ses domaines dans %s : sa copie modifierait ceux de l'original. Déplacez-les ensemble.", o.Names[l.From], o.Names[l.To])
		case out && in:
			if l.Port > 0 {
				sharp[l.To] = append(sharp[l.To], l.Port)
			}
			readdress(list, l, to)
		case in && !routed:
			if l.Port > 0 {
				sharp[l.To] = append(sharp[l.To], l.Port)
			}
			plan.Left = append(plan.Left, core.MoveCall{From: o.Names[l.From], To: o.Names[l.To], Host: l.Host, Port: l.Port})
		case in:
			sharp[l.To] = append(sharp[l.To], inner(list, l))
		case out:
			if err := t.keep(ctx, f, list, moved, l); err != nil {
				return err
			}
		}
	}
	for _, p := range o.Proxies {
		plan.Sites += len(p.Sites)
		for _, x := range p.Turns {
			turn := t.aim(p.Service, x, moved)
			plan.Turns = append(plan.Turns, turn)
			if moved[x.Service] != "" {
				sharp[x.Service] = append(sharp[x.Service], x.Port)
			}
		}
	}
	for _, b := range list {
		for _, why := range b.Refused {
			refuse("%s : %s", b.Name, why)
		}
		if !f.Reader.Pulled(ctx, b.Image) {
			refuse("%s : son image %s n'existe que sur ce serveur. Publiez-la d'abord dans un registre.", b.Name, b.Image)
		}
		if b.Global {
			b.Notes = append(b.Notes, "Il a une copie par serveur. Il en aura une seule, le cluster n'ayant qu'un serveur.")
		}
		t.mentions(&b, list, moved)
		p := part{from: b, draft: t.draft(b, moved[b.ID], claims)}
		known := sharp[b.ID]
		for _, x := range b.Published {
			known = append(known, x.Target)
			if !slices.Contains(plan.Closed, x.Published) && !o.Public {
				plan.Closed = append(plan.Closed, x.Published)
			}
		}
		p.draft.Ports, p.probed = portsFor(known, b.Exposes, b.Published)
		if err := p.draft.Check(); err != nil {
			refuse("%s : %s", b.Name, err)
		}
		t.parts = append(t.parts, p)
		image, _, _ := strings.Cut(b.Image, "@")
		plan.Services = append(plan.Services, core.MoveItem{ID: b.ID, Name: b.Name, To: p.draft.Name, Image: image, Replicas: b.Replicas,
			Ports: append([]core.DraftPort{}, b.Published...), Doubles: len(known) == 0 && !called[b.ID], Notes: append([]string{}, b.Notes...)})
	}
	for _, d := range o.Domains {
		plan.Domains = append(plan.Domains, d.Order.Names...)
	}
	slices.Sort(plan.Domains)
	return nil
}

// inner rend le port du conteneur qu'une redirection atteint. Elle peut passer
// par le port publié sur le serveur.
func inner(list []core.Blueprint, l core.Link) int {
	for _, b := range list {
		if b.ID != l.To || slices.Contains(b.Exposes, l.Port) {
			continue
		}
		for _, p := range b.Published {
			if p.Published == l.Port {
				return p.Target
			}
		}
	}
	return l.Port
}

// files réunit les secrets ou les fichiers des services, sans doublon.
func files(list []core.Blueprint, of func(core.Blueprint) []core.BlueFile) []item {
	out := []item{}
	for _, b := range list {
		for _, x := range of(b) {
			if slices.ContainsFunc(out, func(i item) bool { return i.id == x.ID }) {
				continue
			}
			name := core.KubeSlug(strings.TrimPrefix(x.Name, b.Stack+"_"))
			if slices.ContainsFunc(out, func(i item) bool { return i.to == name }) {
				name = core.KubeSlug(x.Name)
			}
			out = append(out, item{x.ID, x.Name, name, x.Data})
		}
	}
	return out
}

func readdress(list []core.Blueprint, l core.Link, to string) {
	i := slices.IndexFunc(list, func(b core.Blueprint) bool { return b.ID == l.From })
	if i < 0 || strings.EqualFold(l.Host, to) {
		return
	}
	for n, e := range list[i].Env {
		if key, value, _ := strings.Cut(e, "="); key == l.Via {
			if next := core.Readdress(value, l.Host, to); next != value {
				list[i].Env[n] = key + "=" + next
				list[i].Notes = core.AddOnce(list[i].Notes, "La variable "+key+" appellera « "+to+" » au lieu de « "+l.Host+" ».")
			}
		}
	}
}

// keep prévoit le nom d'un service appelé qui reste sur Docker.
func (t *transfer) keep(ctx context.Context, f *Fleet, list []core.Blueprint, moved map[string]string, l core.Link) error {
	if f.kube.Has(l.To) {
		return nil // il l'appelle déjà par une adresse qui marche depuis Kubernetes
	}
	port := l.Port
	if port == 0 {
		var err error
		if port, err = f.Reader.OnlyPort(ctx, l.To); err != nil || port == 0 {
			t.plan.Refused = append(t.plan.Refused, t.order.Names[l.From]+" appelle "+t.order.Names[l.To]+", qui reste sur Docker, sans dire sur quel port. Déplacez-les ensemble, ou écrivez le port dans la variable "+l.Via+".")
			return err
		}
	}
	name := t.nameCall(l.Host, t.order.Names[l.To], l.To, port, moved)
	readdress(list, l, name)
	t.plan.Passages = append(t.plan.Passages, core.MoveCall{From: t.order.Names[l.From], To: t.order.Names[l.To], Host: name, Port: port})
	if !slices.ContainsFunc(t.calls, func(c call) bool { return c.name == name }) {
		t.calls = append(t.calls, call{l.From, l.To, name, port})
	}
	return nil
}

// nameCall choisit le nom, dans l'espace, d'un service resté sur Docker : celui
// que l'appelant emploie déjà si possible.
func (t *transfer) nameCall(host, full, to string, port int, moved map[string]string) string {
	taken := func(n string) bool {
		for _, x := range moved {
			if x == n {
				return true
			}
		}
		return slices.ContainsFunc(t.calls, func(c call) bool { return c.name == n && (c.to != to || c.port != port) })
	}
	name := core.KubeSlug(host)
	if taken(name) {
		name = core.KubeSlug(full)
	}
	if taken(name) {
		name = core.KubeSlug(full + "-" + strconv.Itoa(port))
	}
	return name
}

// npmBases sont les variables par lesquelles NPM trouve sa base.
var npmBases = []string{"DB_MYSQL_HOST", "DB_POSTGRES_HOST"}

// aim dit où la copie d'un NPM enverra les visiteurs d'une cible, et prévoit un
// passage si elle reste sur Docker.
func (t *transfer) aim(proxy string, x core.MoveTurn, moved map[string]string) core.MovedTurn {
	out := core.MovedTurn{Proxy: proxy, Name: x.Name, Turn: core.Turn{Host: x.Host, Port: x.Port, ToPort: x.Port}}
	at := func(name string) string { return core.KubeHost(name + "." + t.order.Space) }
	switch {
	case x.Service == proxy:
		out.To = "127.0.0.1"
	case moved[x.Service] != "":
		out.To = at(moved[x.Service])
	default:
		i := slices.IndexFunc(t.calls, func(c call) bool { return c.to == x.Service && c.port == x.Port })
		if i < 0 {
			i = len(t.calls)
			t.calls = append(t.calls, call{proxy, x.Service, t.nameCall(x.Host, x.Name, x.Service, x.Port, moved), x.Port})
		}
		out.To = at(t.calls[i].name)
	}
	return out
}

// mentions signale un ancien nom écrit là où Nexora ne le remplace pas.
func (t *transfer) mentions(b *core.Blueprint, list []core.Blueprint, moved map[string]string) {
	for _, x := range list {
		for _, old := range []string{x.Name, x.Short} {
			if old == moved[x.ID] || !strings.Contains(old, "_") {
				continue
			}
			for _, c := range b.Configs {
				if bytes.Contains(c.Data, []byte(old)) {
					b.Notes = core.AddOnce(b.Notes, "Le fichier "+c.Path+" cite « "+old+" ». Dans Kubernetes, ce service s'appelle « "+moved[x.ID]+" » : corrigez-le si c'est une adresse.")
				}
			}
			if strings.Contains(strings.Join(slices.Concat(b.Entrypoint, b.Args), " "), old) {
				b.Notes = core.AddOnce(b.Notes, "Sa commande cite « "+old+" ». Dans Kubernetes, ce service s'appelle « "+moved[x.ID]+" » : corrigez-la si c'est une adresse.")
			}
		}
	}
}

func (t *transfer) draft(b core.Blueprint, name string, claims map[string]string) core.Draft {
	d := core.Draft{
		Orchestrator: core.KindKubernetes, Name: name, Stack: t.order.Space, Mode: "replicated", Replicas: b.Replicas, Image: b.Image,
		Command: b.Args, Env: []core.EnvVar{}, Mounts: []core.Mount{}, Secrets: []core.DraftFile{}, Configs: []core.DraftFile{},
		Limits: b.Limits, StartFirst: b.StartFirst,
	}
	for _, e := range b.Env {
		key, value, _ := strings.Cut(e, "=")
		// Docker garde la dernière valeur d'une variable écrite deux fois.
		if i := slices.IndexFunc(d.Env, func(x core.EnvVar) bool { return x.Name == key }); i >= 0 {
			d.Env[i].Value = value
			continue
		}
		d.Env = append(d.Env, core.EnvVar{Name: key, Value: value})
	}
	for _, m := range b.Mounts {
		x := core.Mount{Type: m.Type, Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}
		if to := claims[m.Source]; to != "" && !m.Shared && m.Type != "tmpfs" {
			x.Type, x.Source = "volume", to
		}
		d.Mounts = append(d.Mounts, x)
	}
	nameOf := func(list []item, id string) string {
		return list[slices.IndexFunc(list, func(i item) bool { return i.id == id })].to
	}
	for _, x := range b.Secrets {
		d.Secrets = append(d.Secrets, core.DraftFile{Name: nameOf(t.secrets, x.ID), Key: entry, Path: x.Path})
	}
	for _, x := range b.Configs {
		d.Configs = append(d.Configs, core.DraftFile{Name: nameOf(t.configs, x.ID), Key: entry, Path: x.Path})
	}
	return d
}

// portsFor réunit les ports à garder joignables dans le cluster. probed est
// vrai si le premier est vraiment utilisé, et pas seulement annoncé par l'image.
func portsFor(known, exposes []int, published []core.DraftPort) (out []core.DraftPort, probed bool) {
	out = []core.DraftPort{}
	add := func(port int, protocol string) {
		if port > 0 && !slices.ContainsFunc(out, func(p core.DraftPort) bool { return p.Target == port && p.Protocol == protocol }) {
			out = append(out, core.DraftPort{Target: port, Protocol: protocol, Mode: "cluster"})
		}
	}
	udp := map[int]bool{}
	for _, p := range published {
		udp[p.Target] = udp[p.Target] || p.Protocol != "tcp"
	}
	for _, p := range known {
		if !udp[p] {
			add(p, "tcp")
		}
	}
	probed = len(out) > 0
	for _, p := range published {
		add(p.Target, p.Protocol)
	}
	for _, p := range exposes {
		add(p, "tcp")
	}
	return out, probed
}

func hauls(list []core.MoveVolume) []swarm.Haul {
	out := []swarm.Haul{}
	for _, v := range list {
		out = append(out, swarm.Haul{Source: v.From, Folder: v.Folder})
	}
	return out
}

// weigh mesure les volumes et refuse ce que la copie abîmerait ou ne ferait pas tenir.
func (f *Fleet) weigh(ctx context.Context, t *transfer, list []core.Blueprint) error {
	plan := &t.plan
	for _, h := range hauls(plan.Volumes) {
		others, err := f.Reader.Sharers(ctx, h, t.order.Services)
		if err != nil {
			return err
		}
		if len(others) > 0 {
			plan.Refused = append(plan.Refused, h.Source+" sert aussi à "+strings.Join(others, ", ")+", qui resterait hors de Kubernetes : chacun écrirait dans sa propre copie. Déplacez-les ensemble.")
		}
	}
	sizes, err := f.Reader.Weigh(ctx, hauls(plan.Volumes))
	if err != nil {
		return err
	}
	total, free := int64(0), int64(-1)
	for i, s := range sizes {
		plan.Volumes[i].Bytes = s.Bytes
		if total += s.Bytes; free < 0 || s.Free < free {
			free = s.Free
		}
	}
	if free >= 0 && total > free {
		plan.Refused = append(plan.Refused, fmt.Sprintf("Il n'y a pas assez de place sur le disque : %d Mio à copier, %d Mio disponibles en gardant une marge pour le serveur.", total>>20, free>>20))
	}
	alone(t, sizes)
	return nil
}

// alone laisse en place un fichier seul : il ne se copie pas dans un volume.
func alone(t *transfer, sizes []mirror.Size) {
	kept := []core.MoveVolume{}
	for i, v := range t.plan.Volumes {
		if !sizes[i].File {
			kept = append(kept, v)
			continue
		}
		for n := range t.parts {
			p := &t.parts[n]
			for k, m := range p.draft.Mounts {
				if m.Type == "volume" && m.Source == v.To && p.from.Mounts[k].Source == v.From {
					p.draft.Mounts[k].Type, p.draft.Mounts[k].Source = "bind", v.From
					note := "Le fichier " + v.From + " du serveur est partagé avec le service d'origine, il n'est pas copié."
					t.plan.Services[n].Notes = core.AddOnce(t.plan.Services[n].Notes, note)
				}
			}
		}
	}
	t.plan.Volumes = kept
}
