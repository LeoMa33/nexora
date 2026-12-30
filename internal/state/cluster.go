package state

import (
	"context"

	"github.com/LeoMa33/nexora/internal/core"
)

func (s *Store) Swarm(ctx context.Context) (core.Swarm, error) {
	m, err := s.leader()
	if err != nil {
		return core.Swarm{}, err
	}
	return m.Swarm(ctx)
}

func (s *Store) TurnCluster(ctx context.Context, a core.ClusterAction) (core.ClusterAnswer, error) {
	m, err := s.leader()
	if err != nil {
		return core.ClusterAnswer{}, err
	}
	return m.TurnCluster(ctx, a)
}

// CopyCluster garde une copie de l'état du cluster sur le serveur.
func (s *Store) CopyCluster(ctx context.Context) error {
	_, err := s.TurnCluster(ctx, core.ClusterCopyNow)
	return err
}

func (s *Store) SetNode(ctx context.Context, id string, o core.NodeOrder) error {
	m, err := s.leader()
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return m.SetNode(ctx, id, o)
}

func (s *Store) DropNode(ctx context.Context, id string) error {
	m, err := s.leader()
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return m.DropNode(ctx, id)
}

func (s *Store) Waste(ctx context.Context, node string) (core.Waste, error) {
	p, err := s.on(node)
	if err != nil {
		return core.Waste{}, err
	}
	return p.Waste(ctx)
}

func (s *Store) Clean(ctx context.Context, node string, o core.CleanOrder) (core.Cleaned, error) {
	p, err := s.on(node)
	if err != nil {
		return core.Cleaned{}, err
	}
	defer s.refreshSoon()
	return p.Clean(ctx, o)
}
