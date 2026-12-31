package api

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/traffic"
)

func (s *Server) trafficRoutes(api huma.API) {
	type nodeIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
	}
	type turnIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Way  string `path:"way" enum:"on,off"`
	}
	type listIn struct {
		Text    string `query:"text" maxLength:"200"`
		Service string `query:"service" pattern:"^([a-z0-9]{10,64})?$"`
		Failed  bool   `query:"failed"`
		Limit   int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	}
	type oneIn struct {
		ID string `path:"id" pattern:"^[a-z0-9]{1,20}$"`
	}
	huma.Register(api, route("traffic", "GET", "/api/traffic", "Débit de chaque lien"),
		func(context.Context, *none) (*body[traffic.Live], error) {
			return &body[traffic.Live]{s.State.Traffic().Live(time.Now())}, nil
		})
	huma.Register(api, route("requests", "GET", "/api/traffic/requests", "Dernières requêtes entrantes"),
		func(_ context.Context, in *listIn) (*body[[]traffic.Row], error) {
			f := traffic.Filter{Text: in.Text, Service: in.Service, Failed: in.Failed, Limit: in.Limit}
			return &body[[]traffic.Row]{s.State.Traffic().Rows(f, time.Now())}, nil
		})
	huma.Register(api, route("request", "GET", "/api/traffic/requests/{id}", "Parcours d'une requête"),
		func(_ context.Context, in *oneIn) (*body[traffic.Trail], error) {
			t, ok := s.State.Traffic().Trail(in.ID)
			if !ok {
				return nil, huma.Error404NotFound("Cette requête n'est plus en mémoire. Nexora garde les plus récentes.")
			}
			return &body[traffic.Trail]{t}, nil
		})
	huma.Register(api, route("sensor", "GET", "/api/nodes/{node}/sensor", "État de la mesure du trafic"),
		func(ctx context.Context, in *nodeIn) (*body[core.Sensor], error) {
			v, err := s.State.Sensor(ctx, in.Node)
			if err != nil {
				return nil, refused(err, "Serveur introuvable.", "Mesure du trafic", "")
			}
			return &body[core.Sensor]{v}, nil
		})
	huma.Register(api, route("sensor-turn", "POST", "/api/nodes/{node}/sensor/{way}", "Démarrer ou arrêter la mesure du trafic"),
		func(ctx context.Context, in *turnIn) (*none, error) {
			what := map[string]string{"on": "activée", "off": "désactivée"}[in.Way]
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx = context.WithoutCancel(ctx)
			if err := s.State.TurnSensor(ctx, in.Node, in.Way == "on"); err != nil {
				return nil, refused(err, "Serveur introuvable.", "Mesure du trafic", what)
			}
			s.Auth.Record(ctx, "Mesure du trafic", what)
			return &none{}, nil
		})
}
