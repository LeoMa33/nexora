package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/gitwatch"
)

// GitOrder règle un déploiement. Le jeton entre et ne ressort jamais.
type GitOrder struct {
	Rule   gitwatch.Rule `json:"rule"`
	Token  string        `json:"token,omitempty" maxLength:"400"`
	Forget bool          `json:"forget,omitempty"`
}

func (s *Server) gitRoutes(api huma.API) {
	const gone = "Ce déploiement n'existe plus."
	type byLink struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	huma.Register(api, route("git-links", "GET", "/api/git", "Services déployés depuis Git"),
		func(ctx context.Context, _ *struct{}) (*body[[]gitwatch.GitLink], error) {
			list, err := s.Git.List(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &body[[]gitwatch.GitLink]{list}, nil
		})
	save := func(ctx context.Context, id string, o GitOrder, action string) (*body[core.Created], error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		id, err := s.Git.Save(ctx, id, o.Rule, o.Token, o.Forget)
		if err != nil {
			return nil, refused(err, gone, action, o.Rule.Service)
		}
		s.Auth.Record(context.WithoutCancel(ctx), action, o.Rule.Service+", branche "+o.Rule.Branch)
		// Un premier passage tout de suite dit si l'adresse et le jeton sont bons.
		if err := s.Git.Check(ctx, id); err != nil {
			return nil, refused(err, gone, action, o.Rule.Service)
		}
		return &body[core.Created]{core.Created{ID: id}}, nil
	}
	huma.Register(api, route("git-create", "POST", "/api/git", "Déployer un service depuis Git"),
		func(ctx context.Context, in *struct{ Body GitOrder }) (*body[core.Created], error) {
			return save(ctx, "", in.Body, "Déploiement depuis Git ajouté")
		})
	huma.Register(api, route("git-update", "PUT", "/api/git/{id}", "Changer un déploiement depuis Git"),
		func(ctx context.Context, in *struct {
			ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
			Body GitOrder
		}) (*body[core.Created], error) {
			return save(ctx, in.ID, in.Body, "Déploiement depuis Git modifié")
		})
	huma.Register(api, route("git-delete", "DELETE", "/api/git/{id}", "Ne plus déployer depuis Git"),
		func(ctx context.Context, in *byLink) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			l, err := s.Git.Delete(ctx, in.ID)
			if err != nil {
				return nil, refused(err, gone, "Déploiement depuis Git retiré", in.ID)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Déploiement depuis Git retiré", l.Service)
			return &none{}, nil
		})
	huma.Register(api, route("git-check", "POST", "/api/git/{id}/check", "Relire le dépôt tout de suite"),
		func(ctx context.Context, in *byLink) (*none, error) {
			if err := s.Git.Check(ctx, in.ID); err != nil {
				return nil, refused(err, gone, "Dépôt relu", in.ID)
			}
			return &none{}, nil
		})
	huma.Register(api, route("git-deploy", "POST", "/api/git/{id}/deploy", "Déployer la version prête"),
		func(ctx context.Context, in *byLink) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.Git.Deploy(ctx, in.ID); err != nil {
				return nil, refused(err, gone, "Service déployé depuis Git", in.ID)
			}
			return &none{}, nil
		})
}
