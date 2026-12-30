package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// Les noms des actions dans le journal.
var clusterActions = map[core.ClusterAction]string{
	core.ClusterJoinWorker:    "Commande d'ajout affichée, exécutant",
	core.ClusterJoinManager:   "Commande d'ajout affichée, manager",
	core.ClusterRotateWorker:  "Jeton renouvelé, exécutant",
	core.ClusterRotateManager: "Jeton renouvelé, manager",
	core.ClusterLock:          "Verrouillage activé",
	core.ClusterUnlock:        "Verrouillage retiré",
	core.ClusterKey:           "Clé de déverrouillage affichée",
	core.ClusterCopyNow:       "État copié",
}

func (s *Server) clusterRoutes(api huma.API) {
	type actionIn struct {
		Action string `path:"action" enum:"join-worker,join-manager,rotate-worker,rotate-manager,lock,unlock,key,copy"`
	}
	type serverIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
	}
	type setIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Body core.NodeOrder
	}
	type cleanIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Body core.CleanOrder
	}
	const gone = "Ce serveur n'est plus dans le cluster."
	nameOf := func(id string) string {
		for _, n := range s.State.View().Nodes {
			if n.ID == id {
				return n.Name
			}
		}
		return id
	}
	huma.Register(api, route("swarm", "GET", "/api/swarm", "Réglages du cluster Swarm"),
		func(ctx context.Context, _ *struct{}) (*body[core.Swarm], error) {
			v, err := s.State.Swarm(ctx)
			if err != nil {
				return nil, refused(err, "", "Lecture du cluster", "")
			}
			return &body[core.Swarm]{v}, nil
		})
	huma.Register(api, route("swarm-turn", "POST", "/api/swarm/{action}", "Agir sur le cluster Swarm"),
		func(ctx context.Context, in *actionIn) (*body[core.ClusterAnswer], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			a := core.ClusterAction(in.Action)
			v, err := s.State.TurnCluster(ctx, a)
			if err != nil {
				return nil, refused(err, "", "Cluster Swarm", in.Action)
			}
			s.Auth.Record(ctx, "Cluster Swarm", clusterActions[a])
			return &body[core.ClusterAnswer]{v}, nil
		})
	huma.Register(api, route("node-set", "POST", "/api/nodes/{node}", "Régler un serveur du cluster"),
		func(ctx context.Context, in *setIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			name := nameOf(in.Node)
			if err := s.State.SetNode(ctx, in.Node, in.Body); err != nil {
				return nil, refused(err, gone, "Serveur", name)
			}
			what := map[string]string{
				"active": "remis en service", "pause": "mis en pause", "drain": "vidé",
				"manager": "dirige le cluster", "worker": "ne dirige plus le cluster",
			}
			s.Auth.Record(ctx, "Serveur", name+", "+what[in.Body.Available+in.Body.Role])
			return &none{}, nil
		})
	huma.Register(api, route("node-drop", "DELETE", "/api/nodes/{node}", "Retirer un serveur du cluster"),
		func(ctx context.Context, in *serverIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			name := nameOf(in.Node)
			if err := s.State.DropNode(ctx, in.Node); err != nil {
				return nil, refused(err, gone, "Serveur retiré", name)
			}
			s.Auth.Record(ctx, "Serveur retiré", name)
			return &none{}, nil
		})
	huma.Register(api, route("waste", "GET", "/api/nodes/{node}/waste", "Ce qui peut être supprimé d'un serveur"),
		func(ctx context.Context, in *serverIn) (*body[core.Waste], error) {
			v, err := s.State.Waste(ctx, in.Node)
			if err != nil {
				return nil, refused(err, gone, "Mesure du disque", "")
			}
			return &body[core.Waste]{v}, nil
		})
	type engineIn struct {
		Node  string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Fresh bool   `query:"fresh"`
	}
	type upgradeIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Body core.EngineOrder
	}
	huma.Register(api, route("engine", "GET", "/api/nodes/{node}/docker", "Version de Docker d'un serveur, et celle qui peut la remplacer"),
		func(ctx context.Context, in *engineIn) (*body[core.EngineSite], error) {
			v, err := s.State.Engine(ctx, in.Node, in.Fresh)
			if err != nil {
				return nil, refused(err, gone, "Version de Docker", "")
			}
			return &body[core.EngineSite]{v}, nil
		})
	huma.Register(api, route("engine-upgrade", "POST", "/api/nodes/{node}/docker", "Mettre Docker à jour sur un serveur"),
		func(ctx context.Context, in *upgradeIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			name := nameOf(in.Node)
			if err := s.State.UpgradeEngine(ctx, in.Node, in.Body); err != nil {
				return nil, refused(err, gone, "Mise à jour de Docker", name)
			}
			s.Auth.Record(ctx, "Mise à jour de Docker lancée", name)
			return &none{}, nil
		})
	huma.Register(api, route("clean", "POST", "/api/nodes/{node}/waste", "Nettoyer un serveur"),
		func(ctx context.Context, in *cleanIn) (*body[core.Cleaned], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			name := nameOf(in.Node)
			v, err := s.State.Clean(ctx, in.Node, in.Body)
			if err != nil {
				return nil, refused(err, gone, "Disque nettoyé", name)
			}
			s.Auth.Record(ctx, "Disque nettoyé", fmt.Sprintf("%s, %d Mio libérés", name, v.Freed>>20))
			return &body[core.Cleaned]{v}, nil
		})
}
