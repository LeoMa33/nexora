package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// MoveForm choisit des services Swarm à faire passer dans Kubernetes.
type MoveForm struct {
	Services []string `json:"services" minItems:"1" maxItems:"50"`
	Space    string   `json:"space" maxLength:"63" doc:"Espace de noms d'arrivée"`
	Try      []string `json:"try" maxItems:"50" doc:"Services à lancer dès l'essai"`
	Print    string   `json:"print,omitempty" maxLength:"64" doc:"Empreinte de l'aperçu confirmé"`
}

type MoveChoice struct {
	Data    bool     `json:"data" doc:"Au retour, reprendre les données écrites dans Kubernetes"`
	Volumes []string `json:"volumes" maxItems:"100" doc:"À la fin, volumes Docker à supprimer"`
}

var moveActions = map[core.MoveAction]string{
	core.MoveSwitch: "Bascule vers Kubernetes", core.MoveReturn: "Retour à Swarm",
	core.MoveDrop: "Copie d'essai retirée", core.MoveFinish: "Originaux retirés de Swarm",
}

func (s *Server) moveRoutes(api huma.API) {
	type formIn struct{ Body MoveForm }
	orderOf := func(f MoveForm) core.MoveOrder {
		return core.MoveOrder{Services: f.Services, Space: f.Space, Try: f.Try, Print: f.Print}
	}
	huma.Register(api, route("move-plan", "POST", "/api/moves/plan", "Aperçu d'un passage de Swarm vers Kubernetes, sans rien modifier"),
		func(ctx context.Context, in *formIn) (*body[core.MovePlan], error) {
			ctx, cancel := context.WithTimeout(ctx, core.MovePlanWait)
			defer cancel()
			plan, err := s.State.PlanMove(ctx, orderOf(in.Body))
			if err != nil {
				return nil, refused(err, goneService, "Aperçu d'un passage", in.Body.Space)
			}
			return &body[core.MovePlan]{plan}, nil
		})
	huma.Register(api, route("move-start", "POST", "/api/moves", "Copier des services Swarm dans Kubernetes, sans arrêter les originaux"),
		func(ctx context.Context, in *formIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			const action = "Copie vers Kubernetes"
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), core.MovePlanWait)
			defer cancel()
			o := orderOf(in.Body)
			if o.Print == "" {
				return nil, huma.Error422UnprocessableEntity("Demandez d'abord un aperçu.")
			}
			o.Auths = map[string]*core.RegistryAuth{}
			for _, x := range s.State.View().Services {
				for _, id := range o.Services {
					if x.ID != id {
						continue
					}
					auth, err := s.Registries.For(ctx, x.Image)
					if err != nil {
						return nil, refused(err, "", action, o.Space)
					}
					if auth != nil {
						o.Auths[x.Image] = auth
					}
				}
			}
			if err := s.State.StartMove(ctx, o); err != nil {
				return nil, refused(err, goneService, action, o.Space)
			}
			s.Auth.Record(ctx, action, o.Space)
			return &none{}, nil
		})
	type stepIn struct {
		ID     string `path:"id" pattern:"^[a-z0-9]{4,20}$"`
		Action string `path:"action" enum:"switch,return,drop,finish"`
		Body   MoveChoice
	}
	huma.Register(api, route("move-step", "POST", "/api/moves/{id}/{action}", "Basculer, revenir, retirer la copie ou les originaux"),
		func(ctx context.Context, in *stepIn) (*none, error) {
			a := core.MoveAction(in.Action)
			space, closing := in.ID, false
			for _, m := range s.State.View().Moves {
				if m.ID == in.ID {
					space, closing = m.Space, m.State == core.MoveEnding && a == core.MoveDrop
				}
			}
			// Fermer le message d'une copie déjà retirée ne change rien.
			if !closing {
				if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
					return nil, fail(err)
				}
			}
			ctx = context.WithoutCancel(ctx)
			if err := s.State.StepMove(ctx, core.MoveStep{ID: in.ID, Action: a, Data: in.Body.Data, Volumes: in.Body.Volumes}); err != nil {
				return nil, refused(err, "Ce passage n'existe plus.", moveActions[a], space)
			}
			if !closing {
				s.Auth.Record(ctx, moveActions[a], space)
			}
			return &none{}, nil
		})
}
