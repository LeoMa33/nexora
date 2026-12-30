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

type NewDomain struct {
	Service     string   `json:"service" pattern:"^[a-z0-9]{10,64}$"`
	Names       []string `json:"names" minItems:"1" maxItems:"20"`
	Port        int      `json:"port" minimum:"1" maximum:"65535"`
	Scheme      string   `json:"scheme" enum:"http,https"`
	Certificate int      `json:"certificate" minimum:"-1" doc:"0 : sans HTTPS, -1 : nouveau certificat Let's Encrypt"`
	List        int      `json:"list" minimum:"0"`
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
		Body NewDomain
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
			err := s.State.AddDomain(ctx, in.ID, b.Service, core.DomainOrder{Names: b.Names, Port: b.Port, Scheme: b.Scheme, Certificate: b.Certificate, List: b.List})
			if err != nil {
				return nil, refused(err, gone, "Domaine créé", names)
			}
			s.Auth.Record(ctx, "Domaine créé", fmt.Sprintf("%s vers %s", names, s.serviceName(b.Service)))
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
