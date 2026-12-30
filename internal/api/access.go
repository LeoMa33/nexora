package api

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

func (s *Server) accessRoutes(api huma.API) {
	type openIn struct{ Body core.LocalOrder }
	type portIn struct {
		Port int `path:"port" minimum:"1024" maximum:"65535"`
	}
	act := func(ctx context.Context, action, target, gone string, run func(context.Context) error) (*none, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		if err := run(ctx); err != nil {
			return nil, refused(err, gone, action, target)
		}
		s.Auth.Record(ctx, action, target)
		return &none{}, nil
	}
	type nodeIn struct {
		Node string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
	}
	type turnIn struct {
		Node   string `path:"node" pattern:"^[a-z0-9]{10,64}$"`
		Action string `path:"action" enum:"on,off,set,keep"`
		Body   core.FirewallOrder
	}
	huma.Register(api, route("firewall", "GET", "/api/nodes/{node}/firewall", "Ports ouverts et pare-feu d'un serveur"),
		func(ctx context.Context, in *nodeIn) (*body[core.Firewall], error) {
			f, err := s.State.Firewall(ctx, in.Node)
			if err != nil {
				return nil, refused(err, "Serveur introuvable.", "Lecture du pare-feu", "")
			}
			return &body[core.Firewall]{f}, nil
		})
	huma.Register(api, route("firewall-turn", "POST", "/api/nodes/{node}/firewall/{action}", "Régler le pare-feu d'un serveur"),
		func(ctx context.Context, in *turnIn) (*none, error) {
			a := core.FirewallAction(in.Action)
			if a == core.FirewallKeep {
				// Seule preuve utile : cette demande est bien arrivée.
				if err := s.State.TurnFirewall(ctx, in.Node, a, in.Body); err != nil {
					return nil, refused(err, "", "Pare-feu", "confirmation")
				}
				return &none{}, nil
			}
			what := map[core.FirewallAction]string{core.FirewallOn: "activé", core.FirewallOff: "désactivé"}[a]
			if a == core.FirewallSet {
				ports := []string{}
				for _, p := range in.Body.Closed {
					ports = append(ports, strconv.Itoa(p.Port)+"/"+p.Protocol)
				}
				what = "ports fermés : " + cmp.Or(strings.Join(ports, ", "), "aucun")
			}
			return act(ctx, "Pare-feu", what, "Serveur introuvable.", func(ctx context.Context) error {
				return s.State.TurnFirewall(ctx, in.Node, a, in.Body)
			})
		})
	huma.Register(api, route("local-open", "POST", "/api/locals", "Ouvrir un service sur 127.0.0.1 du serveur"),
		func(ctx context.Context, in *openIn) (*none, error) {
			target := s.serviceName(in.Body.Service) + ", port " + strconv.Itoa(in.Body.Port)
			return act(ctx, "Accès local ouvert", target, "Ce service n'existe plus.", func(ctx context.Context) error {
				return s.State.OpenLocal(ctx, in.Body)
			})
		})
	huma.Register(api, route("local-close", "DELETE", "/api/locals/{port}", "Fermer un accès local"),
		func(ctx context.Context, in *portIn) (*none, error) {
			return act(ctx, "Accès local fermé", "port "+strconv.Itoa(in.Port), "Cet accès n'existe plus.", func(ctx context.Context) error {
				return s.State.CloseLocal(ctx, in.Port)
			})
		})
}
