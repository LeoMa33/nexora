package api

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gorilla/websocket"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/term"
)

const (
	ticketLife = 30 * time.Second
	// Un terminal oublié se ferme après ce temps sans frappe.
	shellIdle = 30 * time.Minute
)

// ticket autorise une seule ouverture : la connexion d'un terminal ne peut pas
// porter elle-même la confirmation d'identité.
type ticket struct {
	session, service, replica, label string
	until                            time.Time
}

type tickets struct {
	mu   sync.Mutex
	list map[string]ticket
}

func (t *tickets) give(x ticket) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.list == nil {
		t.list = map[string]ticket{}
	}
	for k, old := range t.list {
		if now.After(old.until) {
			delete(t.list, k)
		}
	}
	x.until = now.Add(ticketLife)
	key := rand.Text()
	t.list[key] = x
	return key
}

// take rend un ticket à la session qui l'a demandé, et le détruit.
func (t *tickets) take(key, session string) (ticket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, ok := t.list[key]
	delete(t.list, key)
	return x, ok && x.session == session && time.Now().Before(x.until)
}

type ShellTicket struct {
	Ticket string `json:"ticket"`
}

func (s *Server) shellRoutes(api huma.API) {
	type openIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body struct {
			Replica string `json:"replica" pattern:"^[a-z0-9][a-z0-9.-]{0,252}$"`
		}
	}
	huma.Register(api, route("shell-open", "POST", "/api/services/{id}/shell", "Autoriser l'ouverture d'un terminal"),
		func(ctx context.Context, in *openIn) (*body[ShellTicket], error) {
			sess := sessionOf(ctx)
			if err := s.Auth.Authorize(sess); err != nil {
				return nil, fail(err)
			}
			name := ""
			for _, x := range s.State.View().Services {
				if x.ID == in.ID {
					name = x.Name
				}
			}
			if name == "" {
				return nil, huma.Error404NotFound("Ce service n'existe plus.")
			}
			return &body[ShellTicket]{ShellTicket{s.shells.give(ticket{session: sess.ID, service: in.ID, replica: in.Body.Replica, label: name})}}, nil
		})
}

// shell relie le navigateur au terminal.
func (s *Server) shell(w http.ResponseWriter, r *http.Request) {
	x, ok := s.shells.take(r.PathValue("ticket"), sessionOf(r.Context()).ID)
	if !ok {
		deny(w, http.StatusForbidden, "Cette autorisation a déjà servi ou a expiré.")
		return
	}
	// Upgrade refuse une demande venue d'un autre site.
	ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	cols, _ := strconv.ParseUint(r.URL.Query().Get("cols"), 10, 16)
	rows, _ := strconv.ParseUint(r.URL.Query().Get("rows"), 10, 16)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	sh, err := s.State.OpenShell(ctx, x.service, x.replica, core.TermSize{Cols: uint16(cols), Rows: uint16(rows)}.Sound())
	cancel()
	if err != nil {
		var refusal core.Refusal
		why := "Le terminal n'a pas pu s'ouvrir. Le détail est dans les logs de Nexora."
		switch {
		case errors.As(err, &refusal):
			why = refusal.Error()
		case errors.Is(err, core.ErrNotFound):
			why = "Ce service n'existe plus."
		default:
			slog.Error("terminal refusé", "service", x.label, "erreur", err)
		}
		term.Refuse(ws, why)
		return
	}
	keep := context.WithoutCancel(r.Context())
	s.Auth.Record(keep, "Terminal ouvert", x.label)
	start := time.Now()
	term.Serve(r.Context(), ws, sh, func(quiet time.Duration) string {
		if quiet > shellIdle {
			return "Terminal fermé après 30 minutes sans activité."
		}
		if !s.Auth.Open(keep, x.session) {
			return "Votre session est terminée."
		}
		return ""
	})
	s.Auth.Record(keep, "Terminal fermé", x.label+", durée "+time.Since(start).Round(time.Second).String())
}
