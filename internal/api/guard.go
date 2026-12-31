package api

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// InternetWish est ce qu'un service peut joindre hors du serveur.
type InternetWish struct {
	Cut   bool          `json:"cut" doc:"Vrai pour ne laisser passer que les adresses de allow"`
	Allow []core.Outlet `json:"allow" maxItems:"50"`
}

// CallersWish dit qui peut joindre un service Kubernetes.
type CallersWish struct {
	Only bool          `json:"only" doc:"Vrai pour ne laisser passer que les appelants de list"`
	List []core.Caller `json:"list" maxItems:"100"`
}

func (s *Server) guardRoutes(api huma.API) {
	type internetIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body InternetWish
	}
	type callersIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body CallersWish
	}
	run := func(ctx context.Context, action, target string, do func(context.Context) error) (*none, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		if err := do(ctx); err != nil {
			return nil, refused(err, goneService, action, target)
		}
		s.Auth.Record(ctx, action, target)
		return &none{}, nil
	}
	huma.Register(api, route("service-internet", "POST", "/api/services/{id}/internet", "Régler l'accès d'un service à Internet"),
		func(ctx context.Context, in *internetIn) (*none, error) {
			allow, err := core.CheckOutlets(in.Body.Allow)
			if err != nil {
				return nil, refused(err, goneService, "Accès à Internet", s.serviceName(in.ID))
			}
			what := "autorisé"
			if in.Body.Cut {
				what = "coupé"
				if len(allow) > 0 {
					names := []string{}
					for _, a := range allow {
						names = append(names, a.String())
					}
					what = "limité à " + strings.Join(names, ", ")
				}
			}
			return run(ctx, "Accès à Internet", s.serviceName(in.ID)+", "+what, func(ctx context.Context) error {
				return s.State.SetInternet(ctx, core.InternetOrder{Service: in.ID, Cut: in.Body.Cut, Allow: allow})
			})
		})
	huma.Register(api, route("service-callers", "POST", "/api/services/{id}/callers", "Choisir qui peut appeler un service Kubernetes"),
		func(ctx context.Context, in *callersIn) (*none, error) {
			what := "tous"
			if in.Body.Only {
				names := []string{}
				for _, c := range in.Body.List {
					names = append(names, c.String())
				}
				what = "aucun"
				if len(names) > 0 {
					what = strings.Join(names, ", ")
				}
			}
			return run(ctx, "Appelants permis", s.serviceName(in.ID)+" : "+what, func(ctx context.Context) error {
				return s.State.SetCallers(ctx, core.CallersOrder{Service: in.ID, Only: in.Body.Only, List: in.Body.List})
			})
		})
}
