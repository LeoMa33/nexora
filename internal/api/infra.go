package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
)

const keepAlive = 20 * time.Second

func (s *Server) infraRoutes(api huma.API) {
	huma.Register(api, route("health", "GET", "/api/health", "Nexora répond"),
		func(context.Context, *none) (*none, error) { return &none{}, nil })
	huma.Register(api, route("view", "GET", "/api/view", "Dernier état connu de l'infrastructure"),
		func(context.Context, *none) (*body[state.View], error) { return &body[state.View]{s.State.View()}, nil })
	huma.Register(api, route("metrics", "GET", "/api/metrics", "Dernières mesures"),
		func(context.Context, *none) (*body[state.Metrics], error) {
			return &body[state.Metrics]{s.State.Metrics()}, nil
		})
	type byID struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	huma.Register(api, route("service-history", "GET", "/api/services/{id}/history", "Mesures des 15 dernières minutes"),
		func(_ context.Context, in *byID) (*body[[]state.Point], error) {
			return &body[[]state.Point]{s.State.History(in.ID)}, nil
		})
}

func writeJSON(w io.Writer, v any) { _ = json.NewEncoder(w).Encode(v) }

type sender struct {
	w   http.ResponseWriter
	ctl *http.ResponseController
}

func newSender(w http.ResponseWriter) sender {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	return sender{w, http.NewResponseController(w)}
}

func (s sender) send(name string, data []byte) error {
	// Un navigateur disparu ne doit pas bloquer l'envoi indéfiniment.
	_ = s.ctl.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	return s.ctl.Flush()
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	events, stop := s.State.Subscribe()
	defer stop()
	out := newSender(w)
	tick := time.NewTicker(keepAlive)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-events:
			if !ok || out.send(e.Name, e.Data) != nil {
				return
			}
		case <-tick.C:
			// Une session fermée ailleurs coupe aussi le flux ouvert.
			if c, err := r.Cookie(cookieName); err != nil {
				return
			} else if _, ok := s.Auth.Session(r.Context(), c.Value); !ok {
				return
			}
			if out.send("alive", []byte("{}")) != nil {
				return
			}
		}
	}
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	tail, err := strconv.Atoi(r.URL.Query().Get("tail"))
	if err != nil || tail < 1 || tail > 2000 {
		tail = 300
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	lines := make(chan core.LogLine, 256)
	ended := make(chan error, 1)
	go func() {
		ended <- s.State.Logs(ctx, r.PathValue("id"), core.LogOptions{Tail: tail, Follow: true}, func(l core.LogLine) error {
			select {
			case lines <- l:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()

	out := newSender(w)
	if out.send("open", []byte("{}")) != nil {
		return
	}
	flush := time.NewTicker(120 * time.Millisecond)
	alive := time.NewTicker(keepAlive)
	defer flush.Stop()
	defer alive.Stop()
	var batch []core.LogLine
	push := func() error {
		if len(batch) == 0 {
			return nil
		}
		data, err := json.Marshal(batch)
		batch = batch[:0]
		if err != nil {
			return err
		}
		return out.send("lines", data)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case l := <-lines:
			if batch = append(batch, l); len(batch) >= 500 && push() != nil {
				return
			}
		case <-flush.C:
			if push() != nil {
				return
			}
		case <-alive.C:
			if out.send("alive", []byte("{}")) != nil {
				return
			}
		case err := <-ended:
			for len(lines) > 0 {
				batch = append(batch, <-lines)
			}
			if push() != nil {
				return
			}
			msg := "Le flux de logs s'est arrêté."
			if errors.Is(err, core.ErrNotFound) {
				msg = "Ce service n'existe plus."
			} else if err != nil {
				slog.Warn("logs interrompus", "erreur", err)
			}
			data, _ := json.Marshal(msg)
			_ = out.send("end", data)
			return
		}
	}
}
