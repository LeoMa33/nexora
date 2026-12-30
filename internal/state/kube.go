package state

import (
	"context"
	"reflect"
	"slices"

	"github.com/LeoMa33/nexora/internal/core"
)

const kubeSilent = "Connexion au cluster Kubernetes en cours."

// kube est ce que le serveur retient du cluster relié. last survit à une panne.
type kube struct {
	wanted  bool
	last    *core.Kube
	problem string // du dernier essai de liaison
}

// gated trouve l'agent placé à côté du passage vers le réseau du serveur.
func (s *Store) gated() (*peer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if p.report != nil && p.report.Kube != nil && p.report.Kube.Gate {
			return p, nil
		}
	}
	return nil, core.Refusal("Le passage de Nexora vers le réseau du serveur est fermé. Relancez l'installation de Nexora pour l'ouvrir.")
}

// WantKube dit si un cluster doit être relié. Sinon, ses services quittent la vue.
func (s *Store) WantKube(on bool) {
	s.mu.Lock()
	changed := s.kube.wanted != on
	if changed {
		s.kube = kube{wanted: on, problem: kubeSilent}
	}
	s.mu.Unlock()
	if changed {
		s.refreshSoon()
	}
}

// KubeLost est vrai quand l'agent est là mais n'a pas d'accès.
func (s *Store) KubeLost() bool {
	p, err := s.gated()
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.report != nil && p.report.Kube != nil && !p.report.Kube.Linked
}

// Kube rend le dernier état connu du cluster, et pourquoi il n'est pas à jour.
func (s *Store) Kube() (*core.Kube, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readKube()
}

// readKube s'appelle avec le verrou.
func (s *Store) readKube() (*core.Kube, string) {
	if !s.kube.wanted {
		return nil, ""
	}
	problem := s.kube.problem
	for _, p := range s.peers {
		if p.report != nil && p.report.Kube != nil && p.report.Kube.Linked {
			k := *p.report.Kube
			problem = k.Problem
			if k.Ready {
				s.kube.last = &k
			}
		}
	}
	return s.kube.last, problem
}

func (s *Store) LinkKube(ctx context.Context, a core.KubeAccess) error {
	p, err := s.gated()
	if err == nil {
		err = p.LinkKube(ctx, a)
	}
	s.mu.Lock()
	s.kube.problem = kubeSilent
	if err != nil {
		s.kube.problem = err.Error()
	}
	s.mu.Unlock()
	if err == nil {
		s.look(ctx, p)
	}
	s.refreshSoon()
	return err
}

func (s *Store) UnlinkKube(ctx context.Context) error {
	p, err := s.gated()
	if err != nil {
		return nil // sans agent, il n'y a plus de liaison
	}
	defer s.refreshSoon()
	if err := p.UnlinkKube(ctx); err != nil {
		return err
	}
	s.look(ctx, p)
	return nil
}

// look relit tout de suite un agent dont la liaison vient de changer.
func (s *Store) look(ctx context.Context, p *peer) {
	if r, err := p.Report(ctx); err == nil {
		s.mu.Lock()
		p.report = &r
		s.mu.Unlock()
	}
}

func (s *Store) KubeSite(ctx context.Context) (core.KubeSite, error) {
	p, err := s.gated()
	if err != nil {
		return core.KubeSite{}, err
	}
	return p.KubeSite(ctx)
}

func (s *Store) TurnKube(ctx context.Context, a core.KubeAction) (core.KubeAccess, error) {
	p, err := s.gated()
	if err != nil {
		return core.KubeAccess{}, err
	}
	out, err := p.TurnKube(ctx, a)
	if err == nil && a == core.KubeRemove {
		s.closeRelays(ctx)
	}
	return out, err
}

// addKube pose le cluster à côté de Swarm et de Compose, sans rien mélanger.
func (s *Store) addKube(v *View) {
	k, problem := s.readKube()
	if !s.kube.wanted {
		return
	}
	o := core.Orchestrator{Kind: core.KindKubernetes, Name: "Kubernetes", Problem: problem,
		Capabilities: []core.Capability{core.CapLogs, core.CapMetrics, core.CapStacks, core.CapNetworks, core.CapVolumes, core.CapSecrets}}
	if k != nil {
		o.Version = k.Version
		v.Services = append(v.Services, k.Services...)
		v.Networks = append(v.Networks, k.Networks...)
		v.Volumes = append(v.Volumes, k.Volumes...)
		v.Secrets = append(slices.Clone(v.Secrets), k.Secrets...)
		v.Configs = append(slices.Clone(v.Configs), k.Configs...)
	}
	v.Orchestrators = append(v.Orchestrators, o)
}

// moved compare deux lectures du cluster sans leur heure.
func moved(a, b *core.Kube) bool {
	if a == nil || b == nil {
		return a != b
	}
	x, y := *a, *b
	x.SeenAt = y.SeenAt
	return !reflect.DeepEqual(x, y)
}
