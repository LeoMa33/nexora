package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

// moveOrder complète une demande de passage avec ce que seul le serveur sait :
// qui appelle qui, quels domaines suivent, et les droits du cluster.
func (s *Store) moveOrder(ctx context.Context, o core.MoveOrder) (core.MoveOrder, *peer, error) {
	v := s.View()
	o.Links, o.Names, o.Domains = []core.Link{}, map[string]string{}, []core.MoveDomain{}
	public := false
	slices.Sort(o.Services)
	o.Services = slices.Compact(o.Services)
	o.From = ""
	for _, id := range o.Services {
		i := slices.IndexFunc(v.Services, func(x core.Service) bool { return x.ID == id })
		if i < 0 {
			return o, nil, core.ErrNotFound
		}
		x := v.Services[i]
		if x.Orchestrator == core.KindKubernetes || o.To == x.Orchestrator {
			return o, nil, core.Refusal(x.Name + " est déjà dans cet orchestrateur.")
		}
		if o.From != "" && o.From != x.Orchestrator {
			return o, nil, core.Refusal("Déplacez séparément les services de Swarm et ceux de Compose.")
		}
		o.From = x.Orchestrator
		if slices.ContainsFunc(v.Moves, func(m core.Move) bool {
			return m.State != core.MoveEnding && slices.ContainsFunc(m.Services, func(y core.MoveService) bool { return y.From == id || y.To == id })
		}) {
			return o, nil, core.Refusal(x.Name + " est déjà dans un passage. Terminez-le d'abord.")
		}
		o.Names[id] = x.Name
		public = public || slices.ContainsFunc(x.Ports, func(p core.Port) bool { return p.Published > 0 && !p.Local })
	}
	p, err := s.moverOf(o)
	if err != nil {
		return o, nil, err
	}
	in := func(id string) bool { return slices.Contains(o.Services, id) }
	if o.To == core.KindSwarm {
		// Ni copie ni adresse à changer : NPM sert seulement à contrôler les sites.
		o.Proxies = s.watchers(ctx, v, in)
		return o, p, nil
	}
	for _, l := range slices.Concat(v.Links, v.Missed) {
		if in(l.From) || in(l.To) {
			o.Links = append(o.Links, l)
			o.Names[l.From], o.Names[l.To] = s.nameOf(l.From), s.nameOf(l.To)
		}
	}
	if o.Proxies, err = s.moveProxies(ctx, v, in); err != nil {
		return o, nil, err
	}
	o.Domains, err = s.moveDomains(ctx, v, in)
	if errors.Is(err, askLogin) {
		// L'essai ne touche pas à NPM : la connexion n'est demandée qu'à la bascule.
		o.Domains, err = []core.MoveDomain{}, nil
		for _, l := range v.Links {
			if names := slices.DeleteFunc(slices.Clone(l.Entries), func(e string) bool { return strings.HasPrefix(e, ":") }); in(l.To) && !in(l.From) && len(names) > 0 {
				o.Domains = append(o.Domains, core.MoveDomain{NPM: l.From, Service: l.To, Order: core.DomainOrder{Names: names}})
			}
		}
	}
	if err != nil {
		return o, nil, err
	}
	if public {
		if o.Public, err = s.mayOpen(ctx); err != nil {
			return o, nil, err
		}
	}
	return o, p, nil
}

// moverOf rend l'agent qui fait un passage. Les données d'un projet Compose sont
// sur son serveur : c'est lui qui doit diriger l'orchestrateur d'arrivée.
func (s *Store) moverOf(o core.MoveOrder) (p *peer, err error) {
	if o.To == core.KindSwarm {
		p, err = s.leader()
	} else {
		p, err = s.mover()
	}
	if err != nil || o.From != core.KindCompose {
		return p, err
	}
	for _, id := range o.Services {
		if at, err := s.owner(id); err != nil {
			return nil, err
		} else if at != p {
			return nil, core.Refusal(s.nameOf(id) + " tourne sur un autre serveur que celui qui dirige l'orchestrateur d'arrivée. Ses données ne peuvent pas suivre.")
		}
	}
	return p, nil
}

// mover rend l'agent qui voit à la fois Swarm et Kubernetes.
func (s *Store) mover() (*peer, error) {
	p, err := s.gated()
	if err != nil {
		return nil, err
	}
	m, err := s.leader()
	if err != nil {
		return nil, err
	}
	if k, _ := s.Kube(); !joined(k) || !k.Linked || m != p {
		return nil, core.Refusal("Ce passage demande que Swarm et Kubernetes tournent sur le même serveur, et que le cluster n'en ait qu'un.")
	}
	return p, nil
}

func (s *Store) mayOpen(ctx context.Context) (bool, error) {
	site, err := s.KubeSite(ctx)
	return err == nil && (!site.Ours || site.Public.Balancer), err
}

// moveDomains lit les domaines que NPM envoie à ces services. Il en faut
// l'accès : une bascule qui les oublierait couperait le site.
func (s *Store) moveDomains(ctx context.Context, v View, in func(string) bool) ([]core.MoveDomain, error) {
	out, keepers := []core.MoveDomain{}, map[string][]string{} // entrées attendues, par NPM
	for _, l := range v.Links {
		if in(l.To) && !in(l.From) && len(l.Entries) > 0 {
			keepers[l.From] = append(keepers[l.From], l.Entries...)
		}
	}
	for npm, entries := range keepers {
		got, connected, err := s.Domains(ctx, npm)
		if err != nil {
			return out, err
		}
		if !connected {
			return out, askLogin
		}
		s.mu.Lock()
		i := slices.IndexFunc(s.directory, func(x core.LinkSource) bool { return x.ID == npm })
		far := i < 0 || s.directory[i].Names[core.KubeNet] == nil
		s.mu.Unlock()
		far = far && s.find(npm).Orchestrator != core.KindKubernetes
		if far {
			return out, core.Refusal(s.nameOf(npm) + " n'a aucune sortie vers le serveur : il ne pourrait pas joindre Kubernetes.")
		}
		found := []string{}
		for _, d := range got.Domains {
			if !in(d.Service) {
				continue
			}
			found = append(found, d.Names...)
			out = append(out, core.MoveDomain{NPM: npm, Service: d.Service, Order: core.DomainOrder{
				ID: d.ID, Token: s.npmToken(npm), Names: d.Names, Host: d.Host, Port: d.Port, Scheme: d.Scheme, Certificate: d.Certificate, List: d.List, DomainOptions: d.DomainOptions}})
		}
		for _, e := range entries {
			// Un port publié du serveur suit le service : rien à changer dans NPM.
			if strings.HasPrefix(e, ":") || !slices.Contains(found, e) && !s.published(v, in, npm, e) {
				return out, core.Refusal("NPM redirige " + e + " vers un de ces services d'une façon que Nexora ne sait pas modifier (redirection de port ou chemin particulier). Changez-la dans NPM après la bascule, ou retirez-la.")
			}
		}
	}
	return out, nil
}

// published dit si une entrée de NPM passe par un port publié du serveur.
func (s *Store) published(v View, in func(string) bool, npm, entry string) bool {
	return slices.ContainsFunc(v.Links, func(l core.Link) bool {
		if l.From != npm || !in(l.To) || !slices.Contains(l.Entries, entry) {
			return false
		}
		i := slices.IndexFunc(v.Services, func(x core.Service) bool { return x.ID == l.To })
		return i >= 0 && slices.ContainsFunc(v.Services[i].Ports, func(p core.Port) bool { return p.Published == l.Port && !p.Local })
	})
}

func (s *Store) PlanMove(ctx context.Context, o core.MoveOrder) (core.MovePlan, error) {
	o, p, err := s.moveOrder(ctx, o)
	if err != nil {
		return core.MovePlan{}, err
	}
	return p.PlanMove(ctx, o)
}

func (s *Store) StartMove(ctx context.Context, o core.MoveOrder) error {
	o, p, err := s.moveOrder(ctx, o)
	if err != nil {
		return err
	}
	defer s.lookAgain()
	return p.StartMove(ctx, o)
}

func (s *Store) StepMove(ctx context.Context, o core.MoveStep) error {
	v := s.View()
	i := slices.IndexFunc(v.Moves, func(m core.Move) bool { return m.ID == o.ID })
	if i < 0 {
		return core.ErrNotFound
	}
	m := v.Moves[i]
	if m.Target == core.KindSwarm {
		p, err := s.leader()
		if err != nil {
			return err
		}
		defer s.lookAgain()
		return p.StepMove(ctx, o)
	}
	p, err := s.gated()
	if err != nil {
		return err
	}
	defer s.lookAgain()
	if o.Action == core.MoveFinish {
		o.Spare = spare(v, m)
	}
	if o.Action != core.MoveSwitch && o.Action != core.MoveReturn {
		return p.StepMove(ctx, o)
	}
	if p, err = s.mover(); err != nil {
		return err
	}
	ids, open := []string{}, false
	for _, x := range m.Services {
		ids = append(ids, x.From, x.To)
		open = open || len(x.Published) > 0
	}
	switch {
	case o.Action == core.MoveSwitch:
		if o.Proxies, err = s.moveProxies(ctx, v, func(id string) bool { return slices.Contains(ids, id) }); err != nil {
			return err
		}
	case o.Data: // les cibles ramenées de Kubernetes sont à remettre comme avant
		for _, x := range m.Services {
			if !slices.ContainsFunc(m.Turns, func(t core.MovedTurn) bool { return t.Proxy == x.From }) {
				continue
			}
			got, err := s.proxyDomains(ctx, x.To)
			if err != nil {
				return err
			}
			o.Proxies = append(o.Proxies, core.MoveProxy{Service: x.From, Token: s.npmToken(x.To), Back: s.backTurns(v, m, x, got)})
		}
	}
	if o.Domains, err = s.moveDomains(ctx, v, func(id string) bool { return slices.Contains(ids, id) }); err != nil {
		return err
	}
	if o.Action == core.MoveSwitch && open {
		may, err := s.mayOpen(ctx)
		if err != nil {
			return err
		}
		if !may {
			return core.Refusal("Kubernetes n'a pas encore le droit d'ouvrir des ports publics. Activez-le dans Orchestrateurs, « Ports publics », puis recommencez.")
		}
		for _, x := range m.Services {
			for _, port := range x.Published {
				if name := holder(v, port.Published); name != "" && name != x.Name {
					return core.Refusal(fmt.Sprintf("Le port %d est aussi pris par %s.", port.Published, name))
				}
				if i := slices.IndexFunc(v.Doors, func(d core.KubeDoor) bool { return d.Public && d.Port == port.Published }); i >= 0 {
					return core.Refusal(fmt.Sprintf("Le port %d est déjà pris dans Kubernetes par %s. S'il s'agit de Traefik, coupez-le dans Orchestrateurs, « Ports publics ».", port.Published, v.Doors[i].Name))
				}
			}
		}
	}
	return p.StepMove(ctx, o)
}

// proxyDomains lit les domaines d'un NPM que l'on déplace. Sans accès, sa copie
// garderait des adresses qui n'existent pas dans Kubernetes.
func (s *Store) proxyDomains(ctx context.Context, id string) (core.Domains, error) {
	got, connected, err := s.Domains(ctx, id)
	if err == nil && !connected {
		err = core.Refusal("Connectez d'abord Nexora à " + s.nameOf(id) + " dans la page Domaines : ses cibles changent de nom avec ce passage, et Nexora doit les y corriger.")
	}
	return got, err
}

// moveProxies réunit tout ce que les NPM déplacés appellent, et leurs sites.
func (s *Store) moveProxies(ctx context.Context, v View, in func(string) bool) ([]core.MoveProxy, error) {
	out := []core.MoveProxy{}
	s.mu.Lock()
	routes := slices.Clone(s.routes)
	s.mu.Unlock()
	for _, x := range v.Services {
		if !in(x.ID) || x.Orchestrator == core.KindKubernetes || !strings.Contains(x.Image, "nginx-proxy-manager") {
			continue
		}
		got, err := s.proxyDomains(ctx, x.ID)
		if err != nil {
			return out, err
		}
		p := core.MoveProxy{Service: x.ID, Token: s.npmToken(x.ID), Turns: []core.MoveTurn{}, Sites: []core.Site{}}
		add := func(host string, port int) {
			to := s.targetOf(x.ID, host)
			i := slices.IndexFunc(v.Services, func(y core.Service) bool { return y.ID == to })
			// Une adresse de Kubernetes ou d'Internet vaut aussi pour la copie.
			if i < 0 || v.Services[i].Orchestrator == core.KindKubernetes ||
				slices.ContainsFunc(p.Turns, func(t core.MoveTurn) bool { return strings.EqualFold(t.Host, host) && t.Port == port }) {
				return
			}
			p.Turns = append(p.Turns, core.MoveTurn{Service: to, Name: v.Services[i].Name, Host: host, Port: port})
		}
		known := []string{}
		for _, d := range got.Domains {
			known = append(known, d.Names...)
			host, _, _ := strings.Cut(d.Host, "/")
			add(host, d.Port)
			for _, w := range d.Paths {
				add(w.Host, w.Port)
			}
			p.Sites = append(p.Sites, pagesOf(d)...)
		}
		for _, f := range got.Streams {
			known = append(known, fmt.Sprintf(":%d", f.Port))
			add(f.Host, f.Target)
		}
		for _, r := range routes {
			if r.From != x.ID {
				continue
			}
			for _, e := range r.Entries {
				if !slices.Contains(known, e) {
					return out, core.Refusal("Le compte NPM que Nexora utilise ne voit pas « " + strings.TrimPrefix(e, ":") + " ». Reconnectez Nexora avec un compte administrateur de NPM, dans la page Domaines.")
				}
			}
			add(r.Host, r.Port) // y compris les fichiers écrits à la main
		}
		slices.SortFunc(p.Turns, func(a, b core.MoveTurn) int { return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port)) })
		out = append(out, p)
	}
	return out, nil
}

// pagesOf liste les pages d'un domaine que l'on peut demander à NPM.
func pagesOf(d core.Domain) []core.Site {
	out := []core.Site{}
	for _, n := range d.Names {
		if !d.Enabled || strings.HasPrefix(n, "*") {
			continue
		}
		out = append(out, core.Site{Name: n, TLS: d.Certificate > 0})
		for _, w := range d.Paths {
			if !w.Written && strings.HasPrefix(w.Path, "/") && !strings.ContainsAny(w.Path, " ~^$*") {
				out = append(out, core.Site{Name: n, Path: w.Path, TLS: d.Certificate > 0})
			}
		}
	}
	return out
}

// watchers réunit les NPM connectés qui servent ces services, avec leurs pages. Un
// NPM sans accès est laissé de côté : ce contrôle est un filet, pas une condition.
func (s *Store) watchers(ctx context.Context, v View, in func(string) bool) []core.MoveProxy {
	out := []core.MoveProxy{}
	for _, x := range v.Services {
		if x.Orchestrator == core.KindKubernetes || x.Running == 0 || !strings.Contains(x.Image, "nginx-proxy-manager") {
			continue
		}
		got, connected, err := s.Domains(ctx, x.ID)
		if err != nil || !connected {
			continue
		}
		p := core.MoveProxy{Service: x.ID, Token: s.npmToken(x.ID), Turns: []core.MoveTurn{}, Sites: []core.Site{}}
		for _, d := range got.Domains {
			if in(x.ID) || in(d.Service) || slices.ContainsFunc(d.Paths, func(w core.DomainPath) bool { return in(w.Service) }) {
				p.Sites = append(p.Sites, pagesOf(d)...)
			}
		}
		if len(p.Sites) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// backTurns traduit pour l'original les cibles choisies depuis que NPM tourne dans
// Kubernetes : la bascule ne les connaît pas.
func (s *Store) backTurns(v View, m core.Move, x core.MoveService, got core.Domains) []core.Turn {
	out := []core.Turn{}
	add := func(host string, port int, service string) {
		known := slices.ContainsFunc(m.Turns, func(t core.MovedTurn) bool { return t.Proxy == x.From && t.To == host && t.ToPort == port })
		if known || service == "" || net.ParseIP(host) != nil || slices.ContainsFunc(out, func(t core.Turn) bool { return t.Host == host && t.Port == port }) {
			return
		}
		to := ""
		if i := slices.IndexFunc(v.Doors, func(d core.KubeDoor) bool { return core.KubeHost(d.Name) == host && d.Port == port }); i >= 0 {
			to = v.Doors[i].Host
		} else if y := s.find(service); y.Orchestrator != core.KindKubernetes {
			s.mu.Lock()
			to = cmp.Or(core.HostFor(x.From, service, y.Name, s.directory), y.Name)
			s.mu.Unlock()
		}
		if to != "" {
			out = append(out, core.Turn{Host: host, Port: port, To: to, ToPort: port})
		}
	}
	for _, d := range got.Domains {
		add(d.Host, d.Port, d.Service)
		for _, p := range d.Paths {
			add(p.Host, p.Port, p.Service)
		}
	}
	for _, f := range got.Streams {
		add(f.Host, f.Target, f.Service)
	}
	return out
}

// spare liste les passages vers les originaux que plus rien n'emprunte. Un
// service de Kubernetes qui les appelle encore garde le sien, pour que l'erreur
// se voie.
func spare(v View, m core.Move) []core.MovePassage {
	out := []core.MovePassage{}
	for _, p := range v.Passages {
		gone := slices.ContainsFunc(m.Services, func(x core.MoveService) bool { return x.From == p.To })
		used := slices.ContainsFunc(slices.Concat(v.Links, v.Missed), func(l core.Link) bool {
			return l.To == p.To && slices.ContainsFunc(v.Services, func(x core.Service) bool { return x.ID == l.From && x.Orchestrator == core.KindKubernetes })
		})
		if gone && !used {
			out = append(out, core.MovePassage{ID: p.ID, Port: p.Port})
		}
	}
	return out
}
