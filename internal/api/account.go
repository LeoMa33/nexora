package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/auth"
)

const sessionLife = 30 * 24 * time.Hour

type body[T any] struct{ Body T }

type withCookie struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

type SessionInfo struct {
	State   string `json:"state" enum:"setup,login,ok"`
	Fresh   bool   `json:"fresh" doc:"Identité vérifiée récemment"`
	Passkey bool   `json:"passkey" doc:"Au moins une passkey est enregistrée"`
	Version string `json:"version"`
}

type PasskeyInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UsedAt    time.Time `json:"usedAt"`
}

type OpenSession struct {
	ID        string    `json:"id"`
	Method    string    `json:"method"`
	Agent     string    `json:"agent"`
	Current   bool      `json:"current"`
	CreatedAt time.Time `json:"createdAt"`
	SeenAt    time.Time `json:"seenAt"`
}

type JournalEntry struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Detail string    `json:"detail"`
}

type AccountInfo struct {
	Passkeys []PasskeyInfo  `json:"passkeys"`
	Sessions []OpenSession  `json:"sessions"`
	Journal  []JournalEntry `json:"journal"`
}

type SetupStart struct {
	Code     string `json:"code" maxLength:"40"`
	Password string `json:"password" maxLength:"256"`
}

type SetupFinish struct {
	Code   string `json:"code" maxLength:"40"`
	Digits string `json:"digits" maxLength:"12"`
}

type Credentials struct {
	Password string `json:"password" maxLength:"256"`
	Digits   string `json:"digits" maxLength:"12"`
}

type NewPassword struct {
	Password string `json:"password" maxLength:"256"`
}

// Ceremony porte les options à donner au navigateur pour utiliser une passkey.
type Ceremony struct {
	ID      string `json:"id"`
	Options any    `json:"options"`
}

type CeremonyResult struct {
	ID         string          `json:"id" maxLength:"64"`
	Name       string          `json:"name,omitempty" maxLength:"100"`
	Credential json.RawMessage `json:"credential"`
}

type none struct{}

func route(id, method, path, summary string) huma.Operation {
	op := huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary}
	if method != http.MethodGet {
		op.DefaultStatus = http.StatusOK
	}
	return op
}

func (s *Server) accountRoutes(api huma.API) {
	huma.Register(api, route("session", "GET", "/api/session", "État de la connexion"), s.sessionInfo)

	huma.Register(api, route("setup-start", "POST", "/api/setup/start", "Commencer la création du compte"),
		func(ctx context.Context, in *body[SetupStart]) (*body[auth.Enrollment], error) {
			e, err := s.Auth.StartSetup(ctx, in.Body.Code, in.Body.Password)
			if err != nil {
				return nil, fail(err)
			}
			return &body[auth.Enrollment]{e}, nil
		})
	huma.Register(api, route("setup-finish", "POST", "/api/setup/finish", "Terminer la création du compte"),
		func(ctx context.Context, in *body[SetupFinish]) (*withCookie, error) {
			return s.logged(ctx)(s.Auth.FinishSetup(ctx, in.Body.Code, in.Body.Digits, requestOf(ctx).UserAgent()))
		})
	huma.Register(api, route("login", "POST", "/api/login", "Se connecter par mot de passe et code"),
		func(ctx context.Context, in *body[Credentials]) (*withCookie, error) {
			return s.logged(ctx)(s.Auth.Login(ctx, in.Body.Password, in.Body.Digits, requestOf(ctx).UserAgent()))
		})
	huma.Register(api, route("login-passkey-start", "POST", "/api/login/passkey/start", "Commencer une connexion par passkey"),
		func(ctx context.Context, _ *none) (*body[Ceremony], error) {
			id, opts, err := s.Auth.StartPasskeyLogin(ctx, siteOf(requestOf(ctx)))
			if err != nil {
				return nil, fail(err)
			}
			return &body[Ceremony]{Ceremony{id, opts.Response}}, nil
		})
	huma.Register(api, route("login-passkey-finish", "POST", "/api/login/passkey/finish", "Terminer une connexion par passkey"),
		func(ctx context.Context, in *body[CeremonyResult]) (*withCookie, error) {
			r := requestOf(ctx)
			return s.logged(ctx)(s.Auth.FinishPasskeyLogin(ctx, siteOf(r), in.Body.ID, in.Body.Credential, r.UserAgent()))
		})

	huma.Register(api, route("logout", "POST", "/api/logout", "Se déconnecter"),
		func(ctx context.Context, _ *none) (*withCookie, error) {
			if err := s.Auth.Close(ctx, sessionOf(ctx).ID); err != nil {
				return nil, fail(err)
			}
			return &withCookie{cookie(requestOf(ctx), "", 0)}, nil
		})
	huma.Register(api, route("confirm", "POST", "/api/account/confirm", "Confirmer son identité"),
		func(ctx context.Context, in *body[Credentials]) (*none, error) {
			return done(s.Auth.Confirm(ctx, sessionOf(ctx), in.Body.Password, in.Body.Digits))
		})
	huma.Register(api, route("account", "GET", "/api/account", "Passkeys, sessions et activité"), s.accountInfo)
	huma.Register(api, route("password", "POST", "/api/account/password", "Changer le mot de passe"),
		func(ctx context.Context, in *body[NewPassword]) (*none, error) {
			return done(s.Auth.ChangePassword(ctx, sessionOf(ctx), in.Body.Password))
		})
	huma.Register(api, route("passkey-start", "POST", "/api/account/passkeys/start", "Commencer l'ajout d'une passkey"),
		func(ctx context.Context, _ *none) (*body[Ceremony], error) {
			id, opts, err := s.Auth.StartPasskey(ctx, sessionOf(ctx), siteOf(requestOf(ctx)))
			if err != nil {
				return nil, fail(err)
			}
			return &body[Ceremony]{Ceremony{id, opts.Response}}, nil
		})
	huma.Register(api, route("passkey-finish", "POST", "/api/account/passkeys/finish", "Terminer l'ajout d'une passkey"),
		func(ctx context.Context, in *body[CeremonyResult]) (*none, error) {
			return done(s.Auth.FinishPasskey(ctx, sessionOf(ctx), siteOf(requestOf(ctx)), in.Body.ID, in.Body.Name, in.Body.Credential))
		})
	type byID struct {
		ID string `path:"id" maxLength:"1400"`
	}
	huma.Register(api, route("passkey-delete", "DELETE", "/api/account/passkeys/{id}", "Supprimer une passkey"),
		func(ctx context.Context, in *byID) (*none, error) {
			return done(s.Auth.DeletePasskey(ctx, sessionOf(ctx), in.ID))
		})
	huma.Register(api, route("session-delete", "DELETE", "/api/account/sessions/{id}", "Fermer une session"),
		func(ctx context.Context, in *byID) (*none, error) { return done(s.Auth.Close(ctx, in.ID)) })
}

func done(err error) (*none, error) {
	if err != nil {
		return nil, fail(err)
	}
	return &none{}, nil
}

func (s *Server) logged(ctx context.Context) func(string, error) (*withCookie, error) {
	return func(token string, err error) (*withCookie, error) {
		if err != nil {
			return nil, fail(err)
		}
		return &withCookie{cookie(requestOf(ctx), token, sessionLife)}, nil
	}
}

func (s *Server) sessionInfo(ctx context.Context, _ *none) (*body[SessionInfo], error) {
	exists, err := s.Auth.HasAccount(ctx)
	if err != nil {
		return nil, fail(err)
	}
	info := SessionInfo{State: "login"}
	sess := sessionOf(ctx)
	switch {
	case !exists:
		info.State = "setup"
	case sess.ID != "":
		info.State, info.Fresh, info.Version = "ok", s.Auth.Fresh(sess), s.Version
	}
	keys, err := s.Auth.Passkeys(ctx)
	if err != nil {
		return nil, fail(err)
	}
	info.Passkey = len(keys) > 0
	return &body[SessionInfo]{info}, nil
}

func (s *Server) accountInfo(ctx context.Context, _ *none) (*body[AccountInfo], error) {
	keys, err := s.Auth.Passkeys(ctx)
	if err != nil {
		return nil, fail(err)
	}
	sessions, err := s.Auth.Sessions(ctx)
	if err != nil {
		return nil, fail(err)
	}
	journal, err := s.Auth.Journal(ctx, 50)
	if err != nil {
		return nil, fail(err)
	}
	out := AccountInfo{Passkeys: []PasskeyInfo{}, Sessions: []OpenSession{}, Journal: []JournalEntry{}}
	for _, k := range keys {
		p := PasskeyInfo{ID: k.ID, Name: k.Name, CreatedAt: time.Unix(k.CreatedAt, 0)}
		if k.UsedAt > 0 {
			p.UsedAt = time.Unix(k.UsedAt, 0)
		}
		out.Passkeys = append(out.Passkeys, p)
	}
	current := sessionOf(ctx).ID
	for _, x := range sessions {
		out.Sessions = append(out.Sessions, OpenSession{x.ID, x.Method, x.Agent, x.ID == current, time.Unix(x.CreatedAt, 0), time.Unix(x.SeenAt, 0)})
	}
	for _, j := range journal {
		out.Journal = append(out.Journal, JournalEntry{j.ID, time.Unix(j.At, 0), j.Action, j.Detail})
	}
	return &body[AccountInfo]{out}, nil
}
