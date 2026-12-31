package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

const goneTrial = "Cette nouvelle version n'est plus à l'essai."

func (s *Server) trialRoutes(api huma.API) {
	type startIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body struct {
			Image string         `json:"image" minLength:"1" maxLength:"400" pattern:"^[^\\s@]+(@sha256:[0-9a-f]{64})?$"`
			Mode  core.TrialMode `json:"mode" enum:"canary,bg"`
			Auto  bool           `json:"auto"`
		}
	}
	huma.Register(api, route("trial-start", "POST", "/api/services/{id}/trial", "Lancer une nouvelle version à côté d'un service"),
		func(ctx context.Context, in *startIn) (*body[core.Created], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			const action = "Nouvelle version à l'essai"
			name := s.serviceName(in.ID)
			auth, err := s.Registries.For(ctx, in.Body.Image)
			if err != nil {
				return nil, refused(err, "", action, name)
			}
			made, err := s.State.StartTrial(ctx, in.ID, core.TrialOrder{Image: in.Body.Image, Mode: in.Body.Mode, Auto: in.Body.Auto, Auth: auth})
			if err != nil {
				return nil, refused(err, goneService, action, name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, name+", "+in.Body.Image)
			return &body[core.Created]{made}, nil
		})

	type shareIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body struct {
			Share int `json:"share" minimum:"0" maximum:"100"`
		}
	}
	huma.Register(api, route("trial-share", "POST", "/api/trials/{id}/share", "Changer la part de visiteurs d'une nouvelle version"),
		func(ctx context.Context, in *shareIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			const action = "Part de visiteurs changée"
			name := s.serviceName(in.ID)
			if err := s.State.ShareTrial(ctx, in.ID, in.Body.Share); err != nil {
				return nil, refused(err, goneTrial, action, name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, fmt.Sprintf("%s, %d %%", name, in.Body.Share))
			return &none{}, nil
		})

	type endIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body struct {
			Keep bool `json:"keep"`
		}
	}
	huma.Register(api, route("trial-end", "POST", "/api/trials/{id}/end", "Garder ou retirer une nouvelle version"),
		func(ctx context.Context, in *endIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			action, name, image := "Nouvelle version retirée", s.serviceName(in.ID), ""
			for _, x := range s.State.View().Services {
				if x.ID == in.ID {
					image = x.Image
				}
			}
			var auth *core.RegistryAuth
			if in.Body.Keep {
				action = "Nouvelle version gardée"
				var err error
				if auth, err = s.Registries.For(ctx, image); err != nil {
					return nil, refused(err, "", action, name)
				}
			}
			if err := s.State.EndTrial(ctx, in.ID, in.Body.Keep, auth); err != nil {
				return nil, refused(err, goneTrial, action, name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, name+", "+image)
			return &none{}, nil
		})
}
