package api

import (
	"context"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/history"
)

// Past est ce qui s'est passé, et ce qui a été fait depuis Nexora.
type Past struct {
	Events  []history.Event `json:"events"`
	Actions []JournalEntry  `json:"actions"`
}

func (s *Server) historyRoutes(api huma.API) {
	type serviceIn struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	type serviceSpan struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Span string `query:"span" enum:"jour,semaine,mois" default:"jour"`
	}
	type nodeSpan struct {
		ID   string `path:"id" minLength:"1" maxLength:"64"`
		Span string `query:"span" enum:"jour,semaine,mois" default:"jour"`
	}
	subject := func(id string) (string, error) {
		view := s.State.View()
		i := slices.IndexFunc(view.Services, func(x core.Service) bool { return x.ID == id })
		if i < 0 {
			return "", refused(core.ErrNotFound, "Ce service n'existe plus.", "Lecture de l'historique", id)
		}
		return history.ServiceSubject(view.Services[i]), nil
	}
	trend := func(ctx context.Context, subject, span string) (*body[history.Trend], error) {
		t, err := s.History.Trend(ctx, subject, history.Span(span))
		if err != nil {
			return nil, refused(err, "", "Lecture des mesures", subject)
		}
		return &body[history.Trend]{t}, nil
	}
	huma.Register(api, route("history", "GET", "/api/history", "Événements et actions, les plus récents d'abord"),
		func(ctx context.Context, _ *struct{}) (*body[Past], error) {
			events, err := s.History.Events(ctx, "")
			if err != nil {
				return nil, fail(err)
			}
			acts, err := s.Auth.Journal(ctx, 500)
			if err != nil {
				return nil, fail(err)
			}
			out := Past{Events: events, Actions: []JournalEntry{}}
			for _, j := range acts {
				out.Actions = append(out.Actions, JournalEntry{j.ID, time.Unix(j.At, 0), j.Action, j.Detail})
			}
			return &body[Past]{out}, nil
		})
	huma.Register(api, route("service-events", "GET", "/api/services/{id}/events", "Événements d'un service"),
		func(ctx context.Context, in *serviceIn) (*body[[]history.Event], error) {
			name, err := subject(in.ID)
			if err != nil {
				return nil, err
			}
			list, err := s.History.Events(ctx, name)
			if err != nil {
				return nil, fail(err)
			}
			return &body[[]history.Event]{list}, nil
		})
	huma.Register(api, route("service-trend", "GET", "/api/services/{id}/trend", "Mesures d'un service sur un jour, une semaine ou un mois"),
		func(ctx context.Context, in *serviceSpan) (*body[history.Trend], error) {
			name, err := subject(in.ID)
			if err != nil {
				return nil, err
			}
			return trend(ctx, name, in.Span)
		})
	huma.Register(api, route("node-trend", "GET", "/api/nodes/{id}/trend", "Mesures d'un serveur sur un jour, une semaine ou un mois"),
		func(ctx context.Context, in *nodeSpan) (*body[history.Trend], error) {
			return trend(ctx, history.NodeSubject(in.ID), in.Span)
		})
}
