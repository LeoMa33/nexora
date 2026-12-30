package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"github.com/LeoMa33/nexora/internal/core"
)

const apart = core.Refusal("Docker et Kubernetes ne se joignent que s'ils tournent sur le même serveur, et ce cluster est ailleurs ou en réunit plusieurs.")

// joined dit si Docker et Kubernetes peuvent se joindre sur ce serveur.
func joined(k *core.Kube) bool { return k != nil && k.Near && len(k.Nodes) == 1 }

// bridge relie dans la vue les services de Docker et ceux de Kubernetes.
// S'appelle avec le verrou.
func (s *Store) bridge(v *View, directory []core.LinkSource, calls []core.Link) []core.LinkSource {
	v.Doors, v.Passages = []core.KubeDoor{}, []core.Passage{}
	k, _ := s.readKube()
	v.Joined = joined(k)
	if k == nil {
		return directory
	}
	v.Doors = append(v.Doors, k.Doors...)
	for _, p := range k.Passages {
		p.State, p.Problem = core.LocalFailed, "Le relais a disparu. Retirez ce passage, puis ouvrez-le de nouveau."
		if i := slices.IndexFunc(s.relays, func(l core.Local) bool { return l.Port == p.Port }); i >= 0 {
			p.State, p.Problem = s.relays[i].State, s.relays[i].Problem
		}
		kind := core.KindSwarm
		if p.Compose {
			kind = core.KindCompose
		}
		if i := slices.IndexFunc(v.Services, func(x core.Service) bool { return x.Name == p.Service && x.Orchestrator == kind }); i >= 0 {
			p.To = v.Services[i].ID
		} else {
			p.State, p.Problem = core.LocalFailed, p.Service+" n'existe plus."
		}
		v.Passages = append(v.Passages, p)
	}
	near := map[string]bool{}
	if v.Joined {
		here := ""
		for _, p := range s.peers {
			if p.report != nil && p.report.Kube != nil && p.report.Kube.Gate {
				here = p.report.NodeID
			}
		}
		for _, x := range v.Services {
			near[x.ID] = x.Orchestrator != core.KindKubernetes && leaves(x, v.Networks) && !slices.ContainsFunc(x.Tasks, func(t core.ServiceTask) bool {
				return t.State == "running" && t.NodeID != here
			})
		}
	}
	directory, links, missed := core.Bridge(directory, calls, *k, v.Passages, near)
	v.Links, v.Missed = append(slices.Clone(v.Links), links...), append(slices.Clone(v.Missed), missed...)
	return directory
}

// leaves dit si un service a une sortie vers son serveur. Un réseau interne
// n'en a pas.
func leaves(x core.Service, networks []core.Network) bool {
	if len(x.Networks) == 0 || slices.ContainsFunc(x.Ports, func(p core.Port) bool { return p.Published > 0 && p.Mode != "relay" }) {
		return true
	}
	return slices.ContainsFunc(networks, func(n core.Network) bool { return !n.Internal && slices.Contains(x.Networks, n.ID) })
}

// kubeDoor trouve l'adresse par laquelle un service de Docker joint un service
// Kubernetes, et la crée s'il n'en a pas sur ce port.
func (s *Store) kubeDoor(ctx context.Context, from, to string, port int) (core.KubeDoor, error) {
	s.mu.Lock()
	k, _ := s.readKube()
	i := slices.IndexFunc(s.directory, func(x core.LinkSource) bool { return x.ID == from })
	out := i >= 0 && s.directory[i].Names[core.KubeNet] != nil
	inside := k != nil && slices.ContainsFunc(k.Services, func(x core.Service) bool { return x.ID == from })
	s.mu.Unlock()
	switch {
	case inside:
	case !joined(k):
		return core.KubeDoor{}, apart
	case !out:
		return core.KubeDoor{}, core.Refusal(s.nameOf(from) + " n'a aucune sortie vers le serveur, ou tourne sur un autre : il ne peut pas joindre Kubernetes.")
	}
	for _, same := range []func(core.KubeDoor) int{func(d core.KubeDoor) int { return d.Port }, func(d core.KubeDoor) int { return d.Target }} {
		// Une adresse publique part avec ses ports publics : l'autre dure plus.
		for _, public := range []bool{false, true} {
			for _, d := range k.Doors {
				if d.Service == to && same(d) == port && d.Public == public {
					return d, nil
				}
			}
		}
	}
	p, err := s.gated()
	if err != nil {
		return core.KubeDoor{}, err
	}
	defer s.refreshSoon()
	return p.AddDoor(ctx, core.DoorOrder{Service: to, Port: port})
}

// holder nomme le service de Docker qui tient un port public du serveur. Swarm
// garde le port d'un service même arrêté.
func holder(v View, port int) string {
	for _, x := range v.Services {
		for _, p := range x.Ports {
			if x.Orchestrator != core.KindKubernetes && (x.Desired > 0 || p.Mode == "ingress") && p.Published == port && !p.Local && p.Protocol == "tcp" {
				return x.Name
			}
		}
	}
	return ""
}

// SetKubePorts rend des ports publics à Kubernetes. Deux services sur un même
// port se voleraient les visiteurs : l'ancien doit d'abord le quitter.
func (s *Store) SetKubePorts(ctx context.Context, o core.KubePorts) error {
	if o.Traefik && !o.Balancer {
		return core.Refusal("Traefik a besoin que Kubernetes puisse ouvrir des ports publics.")
	}
	v := s.View()
	wanted := []int{}
	if o.Traefik {
		wanted = append(wanted, 80, 443)
	}
	for _, d := range v.Doors {
		if d.Public && !o.Balancer {
			return core.Refusal(d.Name + " tient encore le port public " + strconv.Itoa(d.Port) + ". Retirez-lui ce port d'abord : rien n'a été modifié.")
		}
		if d.Public {
			wanted = append(wanted, d.Port)
		}
	}
	for _, port := range wanted {
		if name := holder(v, port); name != "" {
			return core.Refusal(fmt.Sprintf("Le port %d est tenu par %s, hors de Kubernetes. Retirez-lui ce port d'abord : rien n'a été modifié.", port, name))
		}
	}
	p, err := s.gated()
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.SetKubePorts(ctx, o)
}

// OpenDoor donne une adresse fixe à un service Kubernetes.
func (s *Store) OpenDoor(ctx context.Context, o core.DoorOrder) (core.KubeDoor, error) {
	if s.find(o.Service).Orchestrator != core.KindKubernetes {
		return core.KubeDoor{}, core.ErrNotFound
	}
	p, err := s.gated()
	if err != nil {
		return core.KubeDoor{}, err
	}
	defer s.refreshSoon()
	return p.AddDoor(ctx, o)
}

// OpenPassage permet à un service Kubernetes d'appeler par un nom un service
// resté sur Swarm ou Compose. Aucun des deux n'est relancé.
func (s *Store) OpenPassage(ctx context.Context, o core.PassageOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	from, to := s.find(o.From), s.find(o.To)
	if from.Orchestrator != core.KindKubernetes || to.ID == "" || to.Orchestrator == core.KindKubernetes {
		return core.ErrNotFound
	}
	if k, _ := s.Kube(); !joined(k) {
		return apart
	}
	side, err := s.gated()
	if err != nil {
		return err
	}
	p, err := s.owner(o.To)
	if err != nil {
		return err
	}
	if to.Orchestrator == core.KindCompose && p != side {
		return apart
	}
	defer s.refreshSoon()
	relay, err := p.OpenRelay(ctx, core.RelayOrder{Service: o.To, Target: o.Target})
	if err != nil {
		return err
	}
	if err = side.AddPassage(ctx, core.PassageSpec{Order: o, Relay: relay}); err != nil && relay.Fresh {
		if cerr := p.CloseLocal(context.WithoutCancel(ctx), relay.Port); cerr != nil {
			slog.Error("retirer un relais inutile", "port", relay.Port, "erreur", cerr)
		}
	}
	return err
}

// DropPassage retire un nom, et son relais si aucun autre passage ne s'en sert.
func (s *Store) DropPassage(ctx context.Context, id string) error {
	all := s.View().Passages
	i := slices.IndexFunc(all, func(p core.Passage) bool { return p.ID == id })
	if i < 0 {
		return core.ErrNotFound
	}
	side, err := s.gated()
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	if err := side.DropPassage(ctx, id); err != nil {
		return err
	}
	if slices.ContainsFunc(all, func(p core.Passage) bool { return p.ID != id && p.Port == all[i].Port }) {
		return nil
	}
	if err := s.CloseLocal(ctx, all[i].Port); !errors.Is(err, core.ErrNotFound) {
		return err
	}
	return nil
}

// closeRelays retire tous les relais ouverts à un cluster qui n'existe plus.
func (s *Store) closeRelays(ctx context.Context) {
	s.mu.Lock()
	list := slices.Clone(s.relays)
	s.mu.Unlock()
	for _, l := range list {
		if err := s.CloseLocal(ctx, l.Port); err != nil {
			slog.Warn("retirer un relais de Kubernetes", "port", l.Port, "erreur", err)
		}
	}
}
