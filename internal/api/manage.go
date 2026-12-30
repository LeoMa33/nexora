package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// NetworkEdit crée un réseau (Create) ou en modifie un (Network), puis y
// ajoute et en retire des services.
type NetworkEdit struct {
	Network  string        `json:"network,omitempty" pattern:"^[a-z0-9]{0,64}$"`
	Create   string        `json:"create,omitempty" maxLength:"63"`
	Internal bool          `json:"internal,omitempty"`
	Add      []core.Member `json:"add" maxItems:"100"`
	Remove   []string      `json:"remove" maxItems:"100"`
	Overlap  []string      `json:"overlap,omitempty" maxItems:"200"`
}

var journal = map[core.ServiceAction]string{
	core.ActionRestart: "Service relancé", core.ActionScale: "Répliques changées", core.ActionStop: "Service arrêté",
	core.ActionStart: "Service démarré", core.ActionRollback: "Retour à la version précédente", core.ActionRemove: "Service supprimé",
}

func (s *Server) manageRoutes(api huma.API) {
	type editIn struct{ Body NetworkEdit }
	type byID struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	type runIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body core.ServiceOrder
	}
	huma.Register(api, route("network-edit", "POST", "/api/networks", "Créer ou modifier un réseau"),
		func(ctx context.Context, in *editIn) (*body[core.NetworkChange], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			b := in.Body
			if (b.Create == "") == (b.Network == "") || len(b.Add)+len(b.Remove) == 0 {
				return nil, huma.Error422UnprocessableEntity("Choisissez un réseau et au moins un service.")
			}
			name, action := b.Create, "Réseau créé"
			if b.Create == "" {
				name, action = s.networkName(b.Network), "Réseau modifié"
			}
			change, err := s.State.ChangeNetwork(ctx, core.NetworkOrder{Network: b.Network, Create: b.Create, Internal: b.Internal, Add: b.Add, Remove: b.Remove, Overlap: b.Overlap})
			if err != nil {
				return nil, refused(err, "Ce réseau ou un de ces services n'existe plus.", action, name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, fmt.Sprintf("%s, services modifiés : %d", name, len(change.Done)))
			return &body[core.NetworkChange]{change}, nil
		})
	huma.Register(api, route("network-delete", "DELETE", "/api/networks/{id}", "Supprimer un réseau inutilisé"),
		func(ctx context.Context, in *byID) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			name := s.networkName(in.ID)
			if err := s.State.DeleteNetwork(ctx, in.ID); err != nil {
				return nil, refused(err, "Ce réseau n'existe plus.", "Réseau supprimé", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Réseau supprimé", name)
			return &none{}, nil
		})
	huma.Register(api, route("service-run", "POST", "/api/services/{id}/run", "Agir sur un service"),
		func(ctx context.Context, in *runIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			name, action := in.ID, journal[in.Body.Action]
			for _, x := range s.State.View().Services {
				if x.ID == in.ID {
					name = x.Name
				}
			}
			if err := s.State.RunService(ctx, in.ID, in.Body); err != nil {
				return nil, refused(err, "Ce service n'existe plus.", action, name)
			}
			detail := name
			if in.Body.Action == core.ActionScale {
				detail = fmt.Sprintf("%s, %d répliques", name, in.Body.Replicas)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, detail)
			return &none{}, nil
		})
}

func (s *Server) networkName(id string) string {
	for _, n := range s.State.View().Networks {
		if n.ID == id {
			return n.Name
		}
	}
	return id
}
