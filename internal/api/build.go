package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/registry"
)

const goneService = "Ce service n'existe plus."

// SecretCreate crée un secret, sans l'attacher à un service.
type SecretCreate struct {
	Kube  bool   `json:"kube,omitempty"`
	Key   string `json:"key,omitempty" maxLength:"253"`
	Name  string `json:"name" minLength:"1" maxLength:"64"`
	Stack string `json:"stack" maxLength:"63"`
	Value string `json:"value" minLength:"1" maxLength:"512000"`
}

type RegistryLogin struct {
	Host     string `json:"host" maxLength:"253"`
	Username string `json:"username" minLength:"1" maxLength:"255"`
	Password string `json:"password" minLength:"1" maxLength:"4096"`
}

func (s *Server) buildRoutes(api huma.API) {
	type byID struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	type createIn struct{ Body core.Draft }
	type updateIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body core.Draft
	}
	big := func(op huma.Operation) huma.Operation { op.MaxBodyBytes = maxSecretBody; return op }

	huma.Register(api, route("service-draft", "GET", "/api/services/{id}/draft", "Réglages d'un service, sans ses valeurs sensibles"),
		func(ctx context.Context, in *byID) (*body[core.Draft], error) {
			d, err := s.State.Draft(ctx, in.ID)
			if err != nil {
				return nil, refused(err, goneService, "Lecture d'un service", in.ID)
			}
			return &body[core.Draft]{d}, nil
		})
	huma.Register(api, big(route("service-create", "POST", "/api/services", "Créer un service")),
		func(ctx context.Context, in *createIn) (*body[core.Created], error) {
			name := in.Body.FullName()
			o, err := s.order(ctx, in.Body, name)
			if err != nil {
				return nil, err
			}
			made, err := s.State.CreateService(ctx, o)
			if err != nil {
				return nil, refused(err, goneService, "Service créé", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Service créé", name+", "+in.Body.Image)
			return &body[core.Created]{made}, nil
		})
	huma.Register(api, big(route("service-update", "PUT", "/api/services/{id}", "Modifier un service")),
		func(ctx context.Context, in *updateIn) (*none, error) {
			name := in.Body.FullName()
			o, err := s.order(ctx, in.Body, name)
			if err != nil {
				return nil, err
			}
			if err := s.State.UpdateService(ctx, in.ID, o); err != nil {
				return nil, refused(err, goneService, "Service modifié", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Service modifié", name+", "+in.Body.Image)
			return &none{}, nil
		})

	huma.Register(api, big(route("service-preview", "POST", "/api/services/{id}/preview", "Aperçu des changements dans un fichier Compose")),
		func(ctx context.Context, in *updateIn) (*body[core.FilePreview], error) {
			if err := in.Body.Check(); err != nil {
				return nil, refused(err, "", "Service", in.Body.FullName())
			}
			v, err := s.State.PreviewFile(ctx, in.ID, in.Body)
			if err != nil {
				return nil, refused(err, goneService, "Aperçu d'un fichier", in.Body.FullName())
			}
			return &body[core.FilePreview]{v}, nil
		})

	huma.Register(api, route("service-definition", "GET", "/api/services/{id}/definition", "Définition d'un service Swarm, sans ses valeurs sensibles"),
		func(ctx context.Context, in *byID) (*body[core.Definition], error) {
			v, err := s.State.Definition(ctx, in.ID)
			if err != nil {
				return nil, refused(err, goneService, "Lecture d'une définition", s.serviceName(in.ID))
			}
			return &body[core.Definition]{v}, nil
		})
	type definitionIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body struct {
			Text    string `json:"text" minLength:"1" maxLength:"200000"`
			Version uint64 `json:"version"`
			Apply   bool   `json:"apply" doc:"Sans lui, rien ne change"`
		}
	}
	huma.Register(api, big(route("service-redefine", "POST", "/api/services/{id}/definition", "Vérifier ou appliquer une définition écrite à la main")),
		func(ctx context.Context, in *definitionIn) (*body[core.DefinitionPlan], error) {
			name := s.serviceName(in.ID)
			o := core.DefinitionOrder{Text: in.Body.Text, Version: in.Body.Version}
			if in.Body.Apply {
				if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
					return nil, fail(err)
				}
			}
			plan, err := s.State.Redefine(ctx, in.ID, o)
			if err != nil || !in.Body.Apply {
				if err != nil {
					return nil, refused(err, goneService, "Définition d'un service", name)
				}
				return &body[core.DefinitionPlan]{plan}, nil
			}
			o.Apply = true
			if o.Auth, err = s.Registries.For(ctx, plan.Image); err != nil {
				return nil, refused(err, "", "Définition d'un service", name)
			}
			if plan, err = s.State.Redefine(ctx, in.ID, o); err != nil {
				return nil, refused(err, goneService, "Définition d'un service", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Définition modifiée à la main", name)
			return &body[core.DefinitionPlan]{plan}, nil
		})

	type secretIn struct{ Body SecretCreate }
	huma.Register(api, big(route("secret-create", "POST", "/api/secrets", "Créer un secret")),
		func(ctx context.Context, in *secretIn) (*body[core.Created], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			b := in.Body
			made, err := s.State.CreateSecret(ctx, core.SealedOrder{Kube: b.Kube, Key: b.Key, Name: b.Name, Stack: b.Stack, Value: []byte(b.Value)})
			if err != nil {
				return nil, refused(err, "Ce secret n'existe plus.", "Secret créé", b.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Secret créé", b.Name)
			return &body[core.Created]{made}, nil
		})

	type imageIn struct {
		Image string `query:"image" required:"true" minLength:"1" maxLength:"400"`
	}
	huma.Register(api, route("image-versions", "GET", "/api/images/versions", "Versions publiées d'une image"),
		func(ctx context.Context, in *imageIn) (*body[core.Versions], error) {
			auth, err := s.Registries.For(ctx, in.Image)
			if err != nil {
				return nil, refused(err, "", "Lecture d'un registre", in.Image)
			}
			v, err := s.State.ImageVersions(ctx, core.ImageQuery{Image: in.Image, Auth: auth})
			if err != nil {
				return nil, refused(err, "Image introuvable.", "Lecture d'un registre", in.Image)
			}
			return &body[core.Versions]{v}, nil
		})

	type loginIn struct{ Body RegistryLogin }
	type byHost struct {
		Host string `path:"host" maxLength:"253"`
	}
	huma.Register(api, route("registries", "GET", "/api/registries", "Registres privés enregistrés"),
		func(ctx context.Context, _ *none) (*body[[]registry.Entry], error) {
			list, err := s.Registries.List(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &body[[]registry.Entry]{list}, nil
		})
	huma.Register(api, route("registry-save", "POST", "/api/registries", "Enregistrer l'accès à un registre privé"),
		func(ctx context.Context, in *loginIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			host := registry.Clean(in.Body.Host)
			if err := s.Registries.Save(ctx, core.RegistryAuth{Host: host, Username: in.Body.Username, Password: in.Body.Password}); err != nil {
				return nil, refused(err, "", "Registre enregistré", host)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Registre enregistré", host)
			return &none{}, nil
		})
	huma.Register(api, route("registry-delete", "DELETE", "/api/registries/{host}", "Oublier un registre privé"),
		func(ctx context.Context, in *byHost) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.Registries.Delete(ctx, in.Host); err != nil {
				return nil, refused(err, "Ce registre n'est plus enregistré.", "Registre oublié", in.Host)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Registre oublié", in.Host)
			return &none{}, nil
		})
}

// order vérifie l'identité et les réglages, puis joint l'accès au registre.
func (s *Server) order(ctx context.Context, d core.Draft, name string) (core.DraftOrder, error) {
	if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
		return core.DraftOrder{}, fail(err)
	}
	if err := d.Check(); err != nil {
		return core.DraftOrder{}, refused(err, "", "Service", name)
	}
	auth, err := s.Registries.For(ctx, d.Image)
	if err != nil {
		return core.DraftOrder{}, refused(err, "", "Service", name)
	}
	return core.DraftOrder{Draft: d, Auth: auth}, nil
}
