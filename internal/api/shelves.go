package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/flaws"
	"github.com/LeoMa33/nexora/internal/registry"
)

type ShelfClean struct {
	Host string   `json:"host" maxLength:"253"`
	Path string   `json:"path" minLength:"1" maxLength:"300" pattern:"^[a-z0-9]+([._/-]+[a-z0-9]+)*$"`
	IDs  []string `json:"ids" minItems:"1" maxItems:"400"`
}

// shelfRoutes montre les images des registres enregistrés et y fait le ménage.
func (s *Server) shelfRoutes(api huma.API) {
	const gone = "Ce registre n'est plus enregistré."
	ask := func(ctx context.Context, host string, q core.ShelfQuery) (core.ShelfAnswer, error) {
		auth, err := s.Registries.Of(ctx, host)
		if err != nil {
			return core.ShelfAnswer{}, err
		}
		q.Auth = auth
		return s.State.AskShelf(ctx, q)
	}
	type byHost struct {
		Host string `path:"host" maxLength:"253"`
	}
	huma.Register(api, route("shelf", "GET", "/api/registries/{host}/images", "Images d'un registre et droits du compte"),
		func(ctx context.Context, in *byHost) (*body[core.RegistryShelf], error) {
			services := s.State.View().Services
			a, err := ask(ctx, in.Host, core.ShelfQuery{Action: "look", Known: registry.Known(in.Host, services)})
			if err != nil {
				return nil, refused(err, gone, "Lecture d'un registre", in.Host)
			}
			for i := range a.Shelf.Repos {
				a.Shelf.Repos[i].Services = registry.Users(in.Host, a.Shelf.Repos[i].Path, services)
			}
			return &body[core.RegistryShelf]{a.Shelf}, nil
		})
	type byImage struct {
		Host string `path:"host" maxLength:"253"`
		Path string `query:"path" required:"true" minLength:"1" maxLength:"300" pattern:"^[a-z0-9]+([._/-]+[a-z0-9]+)*$"`
	}
	huma.Register(api, route("shelf-versions", "GET", "/api/registries/{host}/versions", "Versions d'une image et services qui s'en servent"),
		func(ctx context.Context, in *byImage) (*body[core.ShelfPage], error) {
			a, err := ask(ctx, in.Host, core.ShelfQuery{Action: "versions", Repo: in.Path})
			if err != nil {
				return nil, refused(err, gone, "Lecture d'un registre", in.Path)
			}
			registry.Mark(in.Host, in.Path, s.State.View().Services, a.Page.Versions)
			return &body[core.ShelfPage]{a.Page}, nil
		})
	type list struct{ Body []flaws.Status }
	huma.Register(api, route("scans", "GET", "/api/scans", "Failles connues des images en service"),
		func(ctx context.Context, _ *none) (*list, error) {
			v, err := s.Flaws.List(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &list{v}, nil
		})
	type scanIn struct {
		Body struct {
			Images []string `json:"images" minItems:"1" maxItems:"500"`
		}
	}
	huma.Register(api, route("scan-ask", "POST", "/api/scans", "Chercher les failles de ces images"),
		func(_ context.Context, in *scanIn) (*none, error) {
			if err := s.Flaws.Ask(in.Body.Images); err != nil {
				return nil, refused(err, "", "Recherche de failles", "")
			}
			return &none{}, nil
		})
	type sweepIn struct {
		ID   string `path:"id" maxLength:"64"`
		Body struct {
			Apply    bool `json:"apply"`
			Untagged bool `json:"untagged"`
			Names    bool `json:"names"`
		}
	}
	huma.Register(api, route("shelf-sweep", "POST", "/api/services/{id}/sweep", "Libérer la place d'un registre qui tourne ici"),
		func(ctx context.Context, in *sweepIn) (*body[core.Sweep], error) {
			view, name := s.State.View(), ""
			for _, x := range view.Services {
				if x.ID == in.ID {
					name = x.Name
				}
			}
			if in.Body.Apply {
				if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
					return nil, fail(err)
				}
				if !view.Online {
					return nil, refused(core.Refusal("Nexora ne voit pas vos services en ce moment : il ne peut pas savoir quelles versions servent encore."), "", "", "")
				}
			}
			a, err := s.State.SweepRegistry(ctx, in.ID, core.SweepOrder{Apply: in.Body.Apply, Untagged: in.Body.Untagged, Names: in.Body.Names, Keep: registry.InUse(view.Services)})
			if err != nil {
				return nil, refused(err, "Ce service n'existe plus.", "Nettoyage d'un registre", name)
			}
			if in.Body.Apply {
				s.Auth.Record(context.WithoutCancel(ctx), "Registre nettoyé", fmt.Sprintf("%s, %d Mo libérés", name, a.Bytes/1_000_000))
			}
			return &body[core.Sweep]{a}, nil
		})
	type cleanIn struct{ Body ShelfClean }
	huma.Register(api, route("shelf-clean", "POST", "/api/registries/clean", "Supprimer d'anciennes versions d'une image"),
		func(ctx context.Context, in *cleanIn) (*body[core.Cleaned], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			b, view := in.Body, s.State.View()
			if !view.Online {
				return nil, refused(core.Refusal("Nexora ne voit pas vos services en ce moment : il ne peut pas savoir quelles versions servent encore."), "", "", "")
			}
			a, err := ask(ctx, b.Host, core.ShelfQuery{Action: "delete", Repo: b.Path, IDs: b.IDs, Keep: registry.Mark(b.Host, b.Path, view.Services, nil)})
			if err != nil {
				return nil, refused(err, gone, "Versions supprimées", b.Path)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Versions supprimées", fmt.Sprintf("%s/%s, %d sur %d", b.Host, b.Path, len(b.IDs)-len(a.Cleaned.Failed), len(b.IDs)))
			return &body[core.Cleaned]{a.Cleaned}, nil
		})
}
