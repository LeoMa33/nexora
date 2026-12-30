package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/alert"
	"github.com/LeoMa33/nexora/internal/pulse"
)

type AlertsEdit struct {
	Plan alert.Choice `json:"plan"`
	// Webhook vide : garder l'adresse enregistrée.
	Webhook string `json:"webhook,omitempty" maxLength:"500"`
}

type AlertsReport struct{ alert.Report }

func (s *Server) alertRoutes(api huma.API) {
	type editIn struct{ Body AlertsEdit }
	huma.Register(api, route("pulse", "GET", "/api/pulse", "Signal envoyé à un service extérieur"),
		func(ctx context.Context, _ *struct{}) (*body[pulse.Pulse], error) {
			r, err := s.Pulse.Report(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &body[pulse.Pulse]{r}, nil
		})
	act := func(ctx context.Context, action, detail string, run func(context.Context) error) (*none, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		if err := run(ctx); err != nil {
			return nil, refused(err, "", action, "Discord")
		}
		s.Auth.Record(ctx, action, detail)
		return &none{}, nil
	}
	huma.Register(api, route("alerts", "GET", "/api/alerts", "État des alertes"),
		func(ctx context.Context, _ *struct{}) (*body[AlertsReport], error) {
			r, err := s.Alerts.Report(ctx)
			if err != nil {
				return nil, refused(err, "", "Lecture des alertes", "")
			}
			return &body[AlertsReport]{AlertsReport{r}}, nil
		})
	huma.Register(api, route("alerts-set", "PUT", "/api/alerts", "Régler les alertes"),
		func(ctx context.Context, in *editIn) (*none, error) {
			detail := ""
			if in.Body.Webhook != "" {
				detail = "nouveau webhook"
			}
			return act(ctx, "Alertes réglées", detail, func(ctx context.Context) error { return s.Alerts.Set(ctx, in.Body.Plan, in.Body.Webhook) })
		})
	huma.Register(api, route("alerts-test", "POST", "/api/alerts/test", "Envoyer un message d'essai"),
		func(ctx context.Context, _ *struct{}) (*none, error) {
			return act(ctx, "Message d'essai envoyé", "", s.Alerts.Test)
		})
	huma.Register(api, route("alerts-drop", "DELETE", "/api/alerts", "Désactiver les alertes et oublier le webhook"),
		func(ctx context.Context, _ *struct{}) (*none, error) {
			return act(ctx, "Alertes désactivées", "", s.Alerts.Drop)
		})
	huma.Register(api, route("pulse-set", "PUT", "/api/pulse", "Régler le signal extérieur"),
		func(ctx context.Context, in *struct {
			Body struct {
				Address string `json:"address" minLength:"9" maxLength:"500"`
			}
		}) (*none, error) {
			return act(ctx, "Signal extérieur réglé", "", func(ctx context.Context) error { return s.Pulse.Set(ctx, in.Body.Address) })
		})
	huma.Register(api, route("pulse-drop", "DELETE", "/api/pulse", "Ne plus envoyer de signal extérieur"),
		func(ctx context.Context, _ *struct{}) (*none, error) {
			return act(ctx, "Signal extérieur retiré", "", s.Pulse.Drop)
		})
}
