package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// ProxyLogin est le compte de NPM. Nexora ne le garde pas.
type ProxyLogin struct {
	Identity string `json:"identity" minLength:"1" maxLength:"200"`
	Secret   string `json:"secret" minLength:"1" maxLength:"500"`
	Code     string `json:"code,omitempty" maxLength:"12"`
}

type ProxyAccess struct {
	NeedCode bool `json:"needCode"`
}

// ProxyDomains est ce que NPM publie. Connected est faux s'il faut se connecter.
type ProxyDomains struct {
	Connected bool `json:"connected"`
	core.Domains
}

type DomainForm struct {
	Service     string   `json:"service" pattern:"^[a-z0-9]{0,64}$" doc:"Vide : garder la destination actuelle"`
	Names       []string `json:"names" minItems:"1" maxItems:"20"`
	Port        int      `json:"port" minimum:"1" maximum:"65535"`
	Scheme      string   `json:"scheme" enum:"http,https"`
	Certificate int      `json:"certificate" minimum:"-1" doc:"0 : sans HTTPS, -1 : nouveau certificat Let's Encrypt"`
	List        int      `json:"list" minimum:"0"`
	core.DomainOptions
}

func (f DomainForm) order(id int) core.DomainOrder {
	return core.DomainOrder{ID: id, Names: f.Names, Port: f.Port, Scheme: f.Scheme, Certificate: f.Certificate, List: f.List, DomainOptions: f.DomainOptions}
}

type DomainSwitch struct {
	Name    string `json:"name" maxLength:"300"`
	Enabled bool   `json:"enabled"`
}

func (s *Server) domainRoutes(api huma.API) {
	type byID struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	type loginIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body ProxyLogin
	}
	type addIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body DomainForm
	}
	type editIn struct {
		ID     string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Domain int    `path:"domain" minimum:"1"`
		Body   DomainForm
	}
	type switchIn struct {
		ID     string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Domain int    `path:"domain" minimum:"1"`
		Body   DomainSwitch
	}
	type dropIn struct {
		ID     string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Domain int    `path:"domain" minimum:"1"`
		Name   string `query:"name" maxLength:"300"`
	}
	const gone = "Ce service n'existe plus."
	huma.Register(api, route("npm-login", "POST", "/api/npm/{id}/login", "Connecter Nexora à NPM"),
		func(ctx context.Context, in *loginIn) (*body[ProxyAccess], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			need, err := s.State.LoginNPM(ctx, in.ID, core.NPMLogin(in.Body))
			if err != nil {
				return nil, refused(err, gone, "Connexion à NPM", s.serviceName(in.ID))
			}
			if !need {
				s.Auth.Record(context.WithoutCancel(ctx), "Nexora connecté à NPM", s.serviceName(in.ID))
			}
			return &body[ProxyAccess]{ProxyAccess{need}}, nil
		})
	huma.Register(api, route("npm-logout", "DELETE", "/api/npm/{id}/login", "Oublier l'accès à NPM"),
		func(_ context.Context, in *byID) (*none, error) {
			s.State.LogoutNPM(in.ID)
			return &none{}, nil
		})
	huma.Register(api, route("npm-domains", "GET", "/api/npm/{id}/domains", "Domaines et certificats de NPM"),
		func(ctx context.Context, in *byID) (*body[ProxyDomains], error) {
			got, connected, err := s.State.Domains(ctx, in.ID)
			if err != nil {
				return nil, refused(err, gone, "Lecture de NPM", s.serviceName(in.ID))
			}
			return &body[ProxyDomains]{ProxyDomains{connected, core.Domains{
				Domains:      append([]core.Domain{}, got.Domains...),
				Certificates: append([]core.Certificate{}, got.Certificates...),
				Lists:        append([]core.AccessList{}, got.Lists...),
				Streams:      append([]core.Stream{}, got.Streams...),
			}}}, nil
		})
	huma.Register(api, route("npm-add", "POST", "/api/npm/{id}/domains", "Créer un domaine vers un service"),
		func(ctx context.Context, in *addIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			b, names := in.Body, strings.Join(in.Body.Names, ", ")
			// La demande va au bout, même si le navigateur se ferme.
			ctx = context.WithoutCancel(ctx)
			err := s.State.SaveDomain(ctx, in.ID, b.Service, b.order(0))
			if err != nil {
				return nil, refused(err, gone, "Domaine créé", names)
			}
			s.Auth.Record(ctx, "Domaine créé", fmt.Sprintf("%s vers %s", names, s.serviceName(b.Service)))
			return &none{}, nil
		})
	huma.Register(api, route("npm-edit", "PUT", "/api/npm/{id}/domains/{domain}", "Modifier un domaine"),
		func(ctx context.Context, in *editIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			ctx, names := context.WithoutCancel(ctx), strings.Join(in.Body.Names, ", ")
			if err := s.State.SaveDomain(ctx, in.ID, in.Body.Service, in.Body.order(in.Domain)); err != nil {
				return nil, refused(err, "Ce domaine ou ce service n'existe plus.", "Domaine modifié", names)
			}
			s.Auth.Record(ctx, "Domaine modifié", names)
			return &none{}, nil
		})
	huma.Register(api, route("npm-switch", "POST", "/api/npm/{id}/domains/{domain}/switch", "Activer ou désactiver un domaine"),
		func(ctx context.Context, in *switchIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			action := "Domaine désactivé"
			if in.Body.Enabled {
				action = "Domaine activé"
			}
			ctx = context.WithoutCancel(ctx)
			if err := s.State.SwitchDomain(ctx, in.ID, in.Domain, in.Body.Enabled); err != nil {
				return nil, refused(err, "Ce domaine n'existe plus.", action, in.Body.Name)
			}
			s.Auth.Record(ctx, action, in.Body.Name)
			return &none{}, nil
		})
	huma.Register(api, route("npm-drop", "DELETE", "/api/npm/{id}/domains/{domain}", "Supprimer un domaine"),
		func(ctx context.Context, in *dropIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.State.DropDomain(ctx, in.ID, in.Domain); err != nil {
				return nil, refused(err, "Ce domaine n'existe plus.", "Domaine supprimé", in.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Domaine supprimé", in.Name)
			return &none{}, nil
		})
}
