package state

import (
	"context"
	"errors"
	"fmt"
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
	for _, id := range o.Services {
		i := slices.IndexFunc(v.Services, func(x core.Service) bool { return x.ID == id })
		if i < 0 {
			return o, nil, core.ErrNotFound
		}
		x := v.Services[i]
		if x.Orchestrator != core.KindSwarm {
			return o, nil, core.Refusal(x.Name + " n'est pas un service Swarm. Pour un projet Compose, importez son fichier dans Kubernetes.")
		}
		o.Names[id] = x.Name
		public = public || slices.ContainsFunc(x.Ports, func(p core.Port) bool { return p.Published > 0 && !p.Local })
	}
	p, err := s.mover()
	if err != nil {
		return o, nil, err
	}
	in := func(id string) bool { return slices.Contains(o.Services, id) }
	for _, l := range slices.Concat(v.Links, v.Missed) {
		if in(l.From) || in(l.To) {
			o.Links = append(o.Links, l)
			o.Names[l.From], o.Names[l.To] = s.nameOf(l.From), s.nameOf(l.To)
		}
	}
	o.Domains, err = s.moveDomains(ctx, v, in)
	if errors.Is(err, askLogin) {
		// L'essai ne touche pas à NPM : la connexion n'est demandée qu'à la bascule.
		o.Domains, err = []core.MoveDomain{}, nil
		for _, l := range v.Links {
			if names := slices.DeleteFunc(slices.Clone(l.Entries), func(e string) bool { return strings.HasPrefix(e, ":") }); in(l.To) && len(names) > 0 {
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
		if in(l.To) && len(l.Entries) > 0 {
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
	p, err := s.gated()
	if err != nil {
		return err
	}
	defer s.lookAgain()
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
			}
		}
	}
	return p.StepMove(ctx, o)
}
