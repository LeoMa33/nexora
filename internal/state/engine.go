package state

import (
	"context"
	"slices"

	"github.com/LeoMa33/nexora/internal/core"
)

// Engine ajoute à l'examen de Docker les services qui ne sont pas revenus
// après la dernière mise à jour.
func (s *Store) Engine(ctx context.Context, node string, fresh bool) (core.EngineSite, error) {
	p, err := s.on(node)
	if err != nil {
		return core.EngineSite{}, err
	}
	v, err := p.Engine(ctx, fresh)
	if err == nil && v.Last != nil {
		v.Last.Missing = missing(s.View().Services, v.Last.Before)
	}
	return v, err
}

// missing liste les services d'avant dont rien ne tourne maintenant. Un service
// supprimé ou arrêté depuis ne manque pas.
func missing(now []core.Service, before []string) []string {
	out := []string{}
	for _, x := range now {
		if x.Orchestrator != core.KindKubernetes && x.Running == 0 && x.Desired > 0 && slices.Contains(before, x.Name) {
			out = append(out, x.Name)
		}
	}
	return out
}

func (s *Store) UpgradeEngine(ctx context.Context, node string, o core.EngineOrder) error {
	p, err := s.on(node)
	if err != nil {
		return err
	}
	o.Before = []string{}
	for _, x := range s.View().Services {
		here := slices.ContainsFunc(x.Tasks, func(t core.ServiceTask) bool { return t.NodeID == node })
		if here && x.Running > 0 && x.Orchestrator != core.KindKubernetes {
			o.Before = append(o.Before, x.Name)
		}
	}
	return p.UpgradeEngine(ctx, o)
}
