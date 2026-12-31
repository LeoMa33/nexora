// Package api sert l'interface et l'API de Nexora.
package api

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/LeoMa33/nexora/internal/alert"
	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/backup"
	"github.com/LeoMa33/nexora/internal/duty"
	"github.com/LeoMa33/nexora/internal/flaws"
	"github.com/LeoMa33/nexora/internal/gitwatch"
	"github.com/LeoMa33/nexora/internal/history"
	"github.com/LeoMa33/nexora/internal/kubelink"
	"github.com/LeoMa33/nexora/internal/pulse"
	"github.com/LeoMa33/nexora/internal/registry"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	cookieName = "nexora"
	maxBody    = 64 << 10
	// Un secret Swarm va jusqu'à 500 Kio, et le JSON l'allonge.
	maxSecretBody = 2 << 20
)

type Server struct {
	Auth  *auth.Service
	State *state.Store
	// Registries garde les accès aux registres privés.
	Registries *registry.Book
	Backups    *backup.Keeper
	Flaws      *flaws.Keeper
	Kube       *kubelink.Keeper
	Alerts     *alert.Keeper
	Logos      *Logos
	Ignored    *Ignored
	History    *history.Keeper
	Duties     *duty.Keeper
	Git        *gitwatch.Keeper
	Pulse      *pulse.Keeper
	Web        fs.FS
	Version    string
	// Hosts sont les noms acceptés en plus de localhost.
	Hosts []string

	shells tickets
}

// public liste les seules routes accessibles sans session.
var public = []string{
	"/api/session", "/api/health", "/api/setup/start", "/api/setup/finish",
	"/api/login", "/api/login/passkey/start", "/api/login/passkey/finish",
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.register(mux)
	mux.HandleFunc("GET /api/stream", s.stream)
	mux.HandleFunc("GET /api/services/{id}/logs", s.logs)
	mux.HandleFunc("GET /api/shells/{ticket}", s.shell)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { deny(w, http.StatusNotFound, "Adresse inconnue.") })
	mux.Handle("/", s.site())

	// CrossOriginProtection refuse les écritures envoyées par un autre site.
	return s.guard(http.NewCrossOriginProtection().Handler(s.session(mux)))
}

// OpenAPI produit la description de l'API, d'où viennent les types de l'interface.
func OpenAPI() ([]byte, error) {
	api := (&Server{Version: "dev"}).register(http.NewServeMux())
	return api.OpenAPI().YAML()
}

func (s *Server) register(mux *http.ServeMux) huma.API {
	// Les listes vides sont envoyées comme telles, jamais comme null.
	huma.DefaultArrayNullable = false
	conf := huma.DefaultConfig("Nexora", s.Version)
	conf.DocsPath, conf.OpenAPIPath, conf.SchemasPath = "", "", ""
	conf.CreateHooks = nil // pas de champ $schema dans les réponses
	conf.FieldsOptionalByDefault = false
	api := humago.New(mux, conf)
	s.accountRoutes(api)
	s.infraRoutes(api)
	s.trafficRoutes(api)
	s.trialRoutes(api)
	s.secretRoutes(api)
	s.configRoutes(api)
	s.keepRoutes(api)
	s.importRoutes(api)
	s.adviceRoutes(api)
	s.domainRoutes(api)
	s.backupRoutes(api)
	s.clusterRoutes(api)
	s.accessRoutes(api)
	s.guardRoutes(api)
	s.alertRoutes(api)
	s.logoRoutes(api)
	s.manageRoutes(api)
	s.buildRoutes(api)
	s.shelfRoutes(api)
	s.historyRoutes(api)
	s.taskRoutes(api)
	s.gitRoutes(api)
	s.kubeRoutes(api)
	s.deskRoutes(api)
	s.moveRoutes(api)
	s.shellRoutes(api)
	return api
}

type ctxKey int

const (
	keySession ctxKey = iota
	keyRequest
)

func sessionOf(ctx context.Context) db.Session { v, _ := ctx.Value(keySession).(db.Session); return v }
func requestOf(ctx context.Context) *http.Request {
	v, _ := ctx.Value(keyRequest).(*http.Request)
	return v
}

// guard refuse les noms d'hôte inconnus (attaque par « DNS rebinding »), borne
// la taille des demandes et pose les en-têtes de sécurité.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.knownHost(r.Host) {
			deny(w, http.StatusMisdirectedRequest, "Nexora n'est pas configuré pour répondre à cette adresse.")
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			// Sans session, rien de long à recevoir. Ensuite, chaque route a sa limite.
			limit := int64(maxSecretBody)
			if slices.Contains(public, r.URL.Path) {
				limit = maxBody
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func (s *Server) knownHost(host string) bool {
	h := hostOnly(host)
	return h == "localhost" || h == "127.0.0.1" || slices.Contains(s.Hosts, h)
}

func (s *Server) session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), keyRequest, r)
		token := ""
		if c, err := r.Cookie(cookieName); err == nil {
			token = c.Value
		}
		sess, ok := s.Auth.Session(ctx, token)
		if !ok && !slices.Contains(public, r.URL.Path) {
			deny(w, http.StatusUnauthorized, "Connectez-vous pour continuer.")
			return
		}
		if ok {
			ctx = context.WithValue(ctx, keySession, sess)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) site() http.Handler {
	files := http.FileServerFS(s.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(s.Web, path); path != "" && err == nil && !info.IsDir() {
			// Les noms des fichiers construits changent avec leur contenu.
			if strings.HasPrefix(path, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(path, "assets/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.Web, "index.html")
	})
}

// site d'origine de la demande, nécessaire aux passkeys.
func siteOf(r *http.Request) auth.Site {
	origin := r.Header.Get("Origin")
	if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
		origin = "http://" + r.Host
	}
	return auth.Site{Host: hostOnly(r.Host), Origin: origin}
}

func cookie(r *http.Request, token string, life time.Duration) http.Cookie {
	c := http.Cookie{
		Name: cookieName, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(life.Seconds()),
		Secure: strings.HasPrefix(siteOf(r).Origin, "https://"),
	}
	if token == "" {
		c.MaxAge = -1
	}
	return c
}

func deny(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	writeJSON(w, map[string]any{"status": status, "title": http.StatusText(status), "detail": msg})
}

// fail traduit une erreur interne. Le détail reste dans les logs du serveur.
func fail(err error) error {
	var refused *auth.Error
	if errors.As(err, &refused) {
		return huma.NewError(refused.Status, refused.Message)
	}
	slog.Error("demande en échec", "erreur", err)
	return huma.NewError(http.StatusInternalServerError, "Une erreur interne est survenue. Le détail est dans les logs de Nexora.")
}
