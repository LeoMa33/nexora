package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/alert"
)

type AlertsEdit struct {
	Plan alert.Choice `json:"plan"`
	// Webhook vide : garder l'adresse enregistrée.
	Webhook string `json:"webhook,omitempty" maxLength:"500"`
}

type AlertsReport struct{ alert.Report }

func (s *Server) alertRoutes(api huma.API) {
	type editIn struct{ Body AlertsEdit }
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
}
