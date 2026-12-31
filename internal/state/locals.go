package state

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/LeoMa33/nexora/internal/core"
)

// OpenLocal s'adresse au serveur du projet Compose, ou au manager pour Swarm.
func (s *Store) OpenLocal(ctx context.Context, o core.LocalOrder) error {
	p, err := s.owner(o.Service)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.OpenLocal(ctx, o)
}

func (s *Store) CloseLocal(ctx context.Context, port int) error {
	p, err := s.leader()
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, x := range s.peers {
		if x.report != nil && slices.ContainsFunc(x.report.Locals, func(l core.Local) bool { return l.Compose && l.Port == port }) {
			p = x
		}
	}
	s.mu.Unlock()
	defer s.refreshSoon()
	return p.CloseLocal(ctx, port)
}

// Ces ports relient les serveurs d'un cluster Swarm entre eux.
var clusterPorts = []int{2377, 7946, 4789}

func (s *Store) on(node string) (*peer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if p.report != nil && p.report.NodeID == node {
			return p, nil
		}
	}
	return nil, core.Refusal("L'agent de ce serveur ne répond pas.")
}

func (s *Store) Firewall(ctx context.Context, node string) (core.Firewall, error) {
	p, err := s.on(node)
	if err != nil {
		return core.Firewall{}, err
	}
	return p.Firewall(ctx)
}

func (s *Store) TurnFirewall(ctx context.Context, node string, a core.FirewallAction, o core.FirewallOrder) error {
	p, err := s.on(node)
	if err != nil {
		return err
	}
	if len(s.View().Nodes) > 1 && slices.ContainsFunc(o.Closed, func(r core.PortRef) bool { return slices.Contains(clusterPorts, r.Port) }) {
		return core.Refusal("Les ports 2377, 7946 et 4789 relient vos serveurs entre eux : les fermer casserait le cluster.")
	}
	return p.TurnFirewall(ctx, a, o)
}

// mergeLocals complète les accès lus dans le cluster avec ce qu'en dit leur
// serveur, qui voit s'ils marchent.
func mergeLocals(all, seen []core.Local) []core.Local {
	for _, l := range seen {
		i := slices.IndexFunc(all, func(x core.Local) bool { return !l.Compose && x.Port == l.Port })
		if i >= 0 {
			all[i] = l
		} else if l.Compose {
			all = append(all, l)
		}
	}
	slices.SortFunc(all, func(a, b core.Local) int { return cmp.Compare(a.Port, b.Port) })
	return all
}

// withLocals montre chaque accès local parmi les ports de son service.
func withLocals(services []core.Service, locals []core.Local) []core.Service {
	for _, l := range locals {
		for i, s := range services {
			if s.Name == l.Service && (s.Orchestrator == core.KindCompose) == l.Compose {
				services[i].Ports = append(slices.Clone(s.Ports), core.Port{
					Target: l.Target, Published: l.Port, Protocol: "tcp", Mode: "relay", Address: "127.0.0.1", Local: true,
				})
			}
		}
	}
	return services
}

// withCuts note les services de Docker privés d'Internet.
func withCuts(services []core.Service, cuts []core.Cut) []core.Service {
	for _, c := range cuts {
		for i, s := range services {
			own := s.Name == c.Name || s.Trial != nil && s.Name == c.Name+core.TrialSuffix
			if own && s.Orchestrator != core.KindKubernetes && (s.Orchestrator == core.KindCompose) == c.Compose {
				services[i].Internet = core.Internet{Cut: true, Allow: c.Allow, Problem: c.Problem}
			}
		}
	}
	return services
}

// SetInternet coupe ou rend Internet à un service. Un service Swarm peut
// tourner sur n'importe quel serveur : chacun reçoit la règle.
func (s *Store) SetInternet(ctx context.Context, o core.InternetOrder) error {
	i := slices.IndexFunc(s.View().Services, func(x core.Service) bool { return x.ID == o.Service })
	if i < 0 {
		return core.ErrNotFound
	}
	x := s.View().Services[i]
	if x.Stack == "nexora" {
		return core.Refusal("Ce service fait marcher Nexora.")
	}
	o.Name, o.Compose = x.Name, x.Orchestrator == core.KindCompose
	if x.Trial != nil {
		return core.Refusal("Cette version à l'essai suit le réglage du service qu'elle remplacera.")
	}
	defer s.refreshSoon()
	if x.Orchestrator != core.KindSwarm {
		p, err := s.owner(o.Service)
		if err != nil {
			return err
		}
		return p.SetInternet(ctx, o)
	}
	s.mu.Lock()
	peers := slices.Collect(maps.Values(s.peers))
	silent := len(s.view.Nodes) - len(s.view.Agents)
	s.mu.Unlock()
	if silent > 0 && o.Cut {
		return core.Refusal("L'agent d'un de vos serveurs ne répond pas : la règle n'y serait pas posée.")
	}
	for _, p := range peers {
		if err := p.SetInternet(ctx, o); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SetCallers(ctx context.Context, o core.CallersOrder) error {
	p, err := s.owner(o.Service)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.SetCallers(ctx, o)
}
