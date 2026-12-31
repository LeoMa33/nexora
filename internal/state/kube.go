package state

import (
	"cmp"
	"context"
	"fmt"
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
	v.Moves, v.Sites = []core.Move{}, []core.KubeSpot{}
	for _, p := range s.peers {
		if p.report != nil && p == s.manager {
			v.Moves = append(v.Moves, p.report.Moves...)
		}
	}
	if !s.kube.wanted {
		return
	}
	o := core.Orchestrator{Kind: core.KindKubernetes, Name: "Kubernetes", Problem: problem,
		Capabilities: []core.Capability{core.CapLogs, core.CapMetrics, core.CapStacks, core.CapNetworks, core.CapVolumes, core.CapSecrets}}
	if k != nil {
		o.Version = k.Version
		v.Services = append(v.Services, k.Services...)
		v.Moves = append(v.Moves, k.Moves...)
		v.Sites = append(v.Sites, k.Sites...)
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

// home rend l'agent qui crée des services pour cet orchestrateur.
func (s *Store) home(kind core.Kind) (*peer, error) {
	if kind != core.KindKubernetes {
		return s.leader()
	}
	p, err := s.gated()
	if err != nil {
		return nil, err
	}
	if k, _ := s.Kube(); k == nil || !k.Linked {
		return nil, core.Refusal("Aucun cluster Kubernetes n'est relié à Nexora.")
	}
	return p, nil
}

// keeper rend l'agent qui tient un secret.
func (s *Store) keeper(id string) (*peer, error) {
	kind := core.KindSwarm
	if slices.ContainsFunc(s.View().Secrets, func(x core.Sealed) bool { return x.ID == id && x.Kube }) {
		kind = core.KindKubernetes
	}
	return s.home(kind)
}

// shelf rend l'agent qui tient un fichier de configuration.
func (s *Store) shelf(id string) (*peer, error) {
	kind := core.KindSwarm
	if slices.ContainsFunc(s.View().Configs, func(x core.Sealed) bool { return x.ID == id && x.Kube }) {
		kind = core.KindKubernetes
	}
	return s.home(kind)
}

func (s *Store) ReadConfig(ctx context.Context, id, key string) (core.ConfigFile, error) {
	m, err := s.shelf(id)
	if err != nil {
		return core.ConfigFile{}, err
	}
	return m.ReadConfig(ctx, id, key)
}

func (s *Store) WriteConfig(ctx context.Context, id string, o core.ConfigOrder) (core.SecretChange, error) {
	m, err := s.shelf(id)
	if err != nil {
		return core.SecretChange{}, err
	}
	defer s.refreshSoon()
	return m.WriteConfig(ctx, id, o)
}

// openable refuse un port public que Kubernetes ne pourrait pas ouvrir : le
// service attendrait sans fin.
func (s *Store) openable(ctx context.Context, d core.Draft) error {
	if d.Orchestrator != core.KindKubernetes || len(d.Ports) == 0 || d.Ports[0].Mode != "balancer" {
		return nil
	}
	site, err := s.KubeSite(ctx)
	if err != nil {
		return err
	}
	if site.Ours && !site.Public.Balancer {
		return core.Refusal("Kubernetes n'a pas le droit d'ouvrir des ports publics. Activez-les d'abord dans Orchestrateurs, « Ports publics ».")
	}
	for _, p := range d.Ports {
		port := cmp.Or(p.Published, p.Target)
		if name := holder(s.View(), port); name != "" {
			return core.Refusal(fmt.Sprintf("Le port %d est déjà pris par %s.", port, name))
		}
	}
	return nil
}

// AskDesk transmet une demande propre à Kubernetes à l'agent qui le tient.
func (s *Store) AskDesk(ctx context.Context, a core.DeskAsk) (core.DeskSaid, error) {
	p, err := s.home(core.KindKubernetes)
	if err != nil {
		return core.DeskSaid{}, err
	}
	return p.AskDesk(ctx, a)
}

func (s *Store) AskCharts(ctx context.Context, q core.ChartQuery) (core.ChartShelf, error) {
	p, err := s.gated()
	if err != nil {
		return core.ChartShelf{}, err
	}
	return p.AskCharts(ctx, q)
}
