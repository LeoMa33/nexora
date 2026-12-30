package state

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Le temps laissé à Swarm pour relancer un service avant de rendre la main.
	settleWait = 75 * time.Second
	settlePoll = time.Second
)

// turn est la part d'un changement qui revient à un agent.
type turn struct {
	peer    *peer
	compose bool
	add     []core.Member
	remove  []string
}

// ChangeNetwork confie la création du réseau à un manager, puis chaque service
// à l'agent qui le tient : un conteneur Compose n'existe que sur son serveur.
// Il vérifie ensuite que chaque service a bien changé de réseau.
//
// Les services Compose passent en premier. Ils ne sont pas relancés, donc un
// refus de Docker s'annule sans que rien d'autre n'ait bougé.
func (s *Store) ChangeNetwork(ctx context.Context, o core.NetworkOrder) (out core.NetworkChange, err error) {
	out = core.NetworkChange{Network: o.Network, Done: []string{}, Failed: []core.ServiceFault{}, Pending: []string{}}
	turns, err := s.turns(o)
	if err != nil {
		return out, err
	}
	// Les noms d'abord : la vue change pendant l'opération.
	names := map[string]string{}
	for _, x := range s.View().Services {
		names[x.ID] = x.Name
	}
	services := []string{}
	for _, t := range turns {
		services = append(services, t.ids()...)
	}
	finish := s.begin(o.Track, services)
	defer func() { finish(out, err) }()
	// Un changement commencé va au bout, même si le navigateur se ferme.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	defer s.refreshSoon()

	maker := (*peer)(nil)
	if o.Create != "" {
		if maker, err = s.maker(&o, turns); err != nil {
			return out, err
		}
		made := o
		made.Add, made.Remove = []core.Member{}, []string{}
		change, err := maker.ChangeNetwork(ctx, made)
		if err != nil {
			return out, err
		}
		out.Network = change.Network
	}
	var joined []turn // ce que ce changement a commencé à faire entrer
	undo := func() {
		for _, t := range joined {
			back := core.NetworkOrder{Network: out.Network, Add: []core.Member{}, Remove: []string{}, Overlap: o.Overlap}
			for _, m := range t.add {
				back.Remove = append(back.Remove, m.Service)
			}
			if _, err := t.peer.ChangeNetwork(ctx, back); err != nil {
				slog.Error("annuler un changement de réseau", "agent", t.peer.addr, "erreur", err)
			}
		}
		if maker != nil {
			go dropSoon(maker, out.Network)
		}
	}
	for _, t := range turns {
		part := core.NetworkOrder{Network: out.Network, Add: t.add, Remove: t.remove, Overlap: o.Overlap}
		change, err := t.peer.ChangeNetwork(ctx, part)
		if len(t.add) > 0 {
			joined = append(joined, t)
		}
		if err == nil && t.compose && len(t.add) > 0 && len(change.Failed) > 0 {
			f := change.Failed[0]
			err = core.Refusal(names[f.Service] + " n'a pas pu changer de réseau. Rien n'a été modifié. Raison donnée par Docker : " + f.Reason)
		}
		if err != nil {
			if len(out.Done) == 0 || t.compose {
				undo()
				return out, err
			}
			for _, id := range t.ids() {
				out.Failed = append(out.Failed, core.ServiceFault{Service: id, Reason: err.Error()})
			}
			continue
		}
		out.Done, out.Failed = append(out.Done, change.Done...), append(out.Failed, change.Failed...)
	}
	s.settle(ctx, turns, &out)

	// Un lien à moitié fait ne sert à rien : les services Compose ressortent, et
	// un réseau créé pour l'occasion disparaît.
	alone := func(t turn) bool {
		return !t.compose && slices.ContainsFunc(t.add, func(m core.Member) bool { return !failed(out, m.Service) })
	}
	if len(out.Failed) > 0 && len(o.Add) > 0 && !slices.ContainsFunc(turns, alone) {
		undo()
		reasons := []string{}
		for _, f := range out.Failed {
			reasons = append(reasons, names[f.Service]+" n'a pas pu changer de réseau. "+f.Reason)
		}
		return out, core.Refusal("Le lien n'a pas été créé. " + strings.Join(reasons, " "))
	}
	return out, nil
}

func failed(c core.NetworkChange, id string) bool {
	return slices.ContainsFunc(c.Failed, func(f core.ServiceFault) bool { return f.Service == id })
}

func (t turn) ids() []string {
	ids := slices.Clone(t.remove)
	for _, m := range t.add {
		ids = append(ids, m.Service)
	}
	return ids
}

// turns répartit les services entre les agents, Compose d'abord.
func (s *Store) turns(o core.NetworkOrder) ([]turn, error) {
	var out []turn
	at := func(id string) (*turn, error) {
		p, err := s.owner(id)
		if err != nil {
			return nil, err
		}
		compose := s.isCompose(id)
		i := slices.IndexFunc(out, func(t turn) bool { return t.peer == p && t.compose == compose })
		if i < 0 {
			i, out = len(out), append(out, turn{peer: p, compose: compose, add: []core.Member{}, remove: []string{}})
		}
		return &out[i], nil
	}
	for _, m := range o.Add {
		t, err := at(m.Service)
		if err != nil {
			return nil, err
		}
		if why := s.closed(m.Service); why != "" {
			return nil, core.Refusal(s.nameOf(m.Service) + " ne peut rejoindre aucun réseau. " + why)
		}
		t.add = append(t.add, m)
	}
	for _, id := range o.Remove {
		t, err := at(id)
		if err != nil {
			return nil, err
		}
		t.remove = append(t.remove, id)
	}
	slices.SortStableFunc(out, func(a, b turn) int {
		switch {
		case a.compose == b.compose:
			return 0
		case a.compose:
			return -1
		}
		return 1
	})
	return out, nil
}

// maker choisit le type du réseau à créer et l'agent qui le crée. Un réseau
// local suffit à des services Compose d'un même serveur. Sinon il faut un
// réseau Swarm, ouvert aux conteneurs s'il y a un service Compose.
func (s *Store) maker(o *core.NetworkOrder, turns []turn) (*peer, error) {
	joining := slices.DeleteFunc(slices.Clone(turns), func(t turn) bool { return len(t.add) == 0 })
	o.Attachable = slices.ContainsFunc(joining, func(t turn) bool { return t.compose })
	o.Local = len(joining) == 1 && joining[0].compose
	if o.Local {
		return joining[0].peer, nil
	}
	return s.leader()
}

// settle attend que Swarm ait relancé les services et garde ce qui a tenu.
func (s *Store) settle(ctx context.Context, turns []turn, out *core.NetworkChange) {
	type item struct {
		peer *peer
		id   string
		in   bool
	}
	var left []item
	for _, t := range turns {
		for _, id := range t.ids() {
			if slices.Contains(out.Done, id) {
				left = append(left, item{t.peer, id, !slices.Contains(t.remove, id)})
			}
		}
	}
	out.Done = []string{}
	for end := time.Now().Add(settleWait); len(left) > 0; {
		left = slices.DeleteFunc(left, func(x item) bool {
			a, err := x.peer.Attachment(ctx, out.Network, x.id, x.in)
			switch {
			case err != nil || a.State == core.AttachmentPending:
				return false
			case a.State == core.AttachmentFailed:
				out.Failed = append(out.Failed, core.ServiceFault{Service: x.id, Reason: a.Reason})
			default:
				out.Done = append(out.Done, x.id)
			}
			return true
		})
		if len(left) == 0 || time.Now().After(end) || ctx.Err() != nil {
			break
		}
		time.Sleep(settlePoll)
	}
	for _, x := range left {
		out.Pending = append(out.Pending, x.id)
	}
}

// dropSoon retire un réseau devenu inutile, une fois ses conteneurs partis.
func dropSoon(p *peer, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for try := 1; ; try++ {
		err := p.DeleteNetwork(ctx, id)
		if err == nil || err == core.ErrNotFound {
			return
		}
		if try == 12 || ctx.Err() != nil {
			slog.Warn("retirer un réseau inutile", "réseau", id, "erreur", err)
			return
		}
		time.Sleep(5 * time.Second)
	}
}

func (s *Store) find(id string) core.Service {
	list := s.View().Services
	if i := slices.IndexFunc(list, func(x core.Service) bool { return x.ID == id }); i >= 0 {
		return list[i]
	}
	return core.Service{Name: "Un service"}
}

func (s *Store) nameOf(id string) string { return s.find(id).Name }
func (s *Store) closed(id string) string { return s.find(id).Closed }
