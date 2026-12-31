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
	"sync"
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

// NewSecret porte la nouvelle valeur d'un secret et les services à relancer.
type NewSecret struct {
	// Key est l'entrée à remplacer, dans un secret Kubernetes.
	Key      string   `json:"key,omitempty" maxLength:"253"`
	Value    string   `json:"value" minLength:"1" maxLength:"512000"`
	Services []string `json:"services" maxItems:"500"`
}

type Relaunch struct {
	Services []string `json:"services" minItems:"1" maxItems:"500"`
}

func (s *Server) secretRoutes(api huma.API) {
	type replaceIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body NewSecret
	}
	type applyIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body Relaunch
	}
	replace := route("secret-replace", "POST", "/api/secrets/{id}/replace", "Remplacer la valeur d'un secret")
	replace.MaxBodyBytes = maxSecretBody
	huma.Register(api, replace, func(ctx context.Context, in *replaceIn) (*body[core.SecretChange], error) {
		return s.changeSecret(ctx, in.ID, "Secret modifié", func() (core.SecretChange, error) {
			return s.State.ReplaceSecret(ctx, in.ID, in.Body.Key, []byte(in.Body.Value), in.Body.Services)
		})
	})
	huma.Register(api, route("secret-apply", "POST", "/api/secrets/{id}/apply", "Relancer des services avec la dernière valeur d'un secret"),
		func(ctx context.Context, in *applyIn) (*body[core.SecretChange], error) {
			return s.changeSecret(ctx, in.ID, "Secret appliqué", func() (core.SecretChange, error) {
				return s.State.ApplySecret(ctx, in.ID, in.Body.Services)
			})
		})
}

func (s *Server) configRoutes(api huma.API) {
	type readIn struct {
		ID  string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Key string `query:"key" maxLength:"253"`
	}
	type writeIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body core.ConfigOrder
	}
	const gone = "Ce fichier n'existe plus. Rechargez la page."
	huma.Register(api, route("config-read", "GET", "/api/configs/{id}", "Contenu d'un fichier de configuration et de ses versions"),
		func(ctx context.Context, in *readIn) (*body[core.ConfigFile], error) {
			f, err := s.State.ReadConfig(ctx, in.ID, in.Key)
			if err != nil {
				return nil, refused(err, gone, "Lecture d'un fichier", in.ID)
			}
			return &body[core.ConfigFile]{f}, nil
		})
	write := route("config-write", "POST", "/api/configs/{id}", "Enregistrer une version, ou relancer des services avec la dernière")
	write.MaxBodyBytes = maxSecretBody
	huma.Register(api, write, func(ctx context.Context, in *writeIn) (*body[core.SecretChange], error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		name := in.ID
		for _, x := range s.State.View().Configs {
			if x.ID == in.ID {
				name = x.Name
			}
		}
		change, err := s.State.WriteConfig(ctx, in.ID, in.Body)
		if err != nil {
			return nil, refused(err, gone, "Fichier modifié", name)
		}
		what := "Fichier appliqué"
		if in.Body.Content != nil {
			what = "Fichier modifié"
			name += fmt.Sprintf(", version %d", in.Body.Base+1)
		}
		s.Auth.Record(context.WithoutCancel(ctx), what, fmt.Sprintf("%s, services relancés : %d", name, len(change.Relaunched)))
		return &body[core.SecretChange]{change}, nil
	})
}

func (s *Server) changeSecret(ctx context.Context, id, action string, run func() (core.SecretChange, error)) (*body[core.SecretChange], error) {
	if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
		return nil, fail(err)
	}
	name := id
	for _, x := range s.State.View().Secrets {
		if x.ID == id {
			name = x.Name
		}
	}
	change, err := run()
	if err != nil {
		return nil, refused(err, "Ce secret n'existe plus. Rechargez la page.", action, name)
	}
	s.Auth.Record(context.WithoutCancel(ctx), action, fmt.Sprintf("%s, services relancés : %d", name, len(change.Relaunched)))
	return &body[core.SecretChange]{change}, nil
}

// refused traduit un refus de l'orchestrateur en message affichable.
func refused(err error, gone, action, target string) error {
	var refusal core.Refusal
	switch {
	case errors.As(err, &refusal):
		return huma.NewError(http.StatusUnprocessableEntity, refusal.Error())
	case errors.Is(err, core.ErrNotFound):
		return huma.NewError(http.StatusNotFound, gone)
	}
	slog.Error("changement refusé", "action", action, "cible", target, "erreur", err)
	return huma.NewError(http.StatusBadGateway, "Docker n'a pas accepté le changement. Le détail est dans les logs de Nexora.")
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

// everyLog remplace l'identifiant d'un service pour lire tous les services.
const everyLog = "tous"

// allLogs suit chaque service qui tourne, avec ses dernières lignes seulement.
// Ceux de Nexora se lisent un par un.
func (s *Server) allLogs(ctx context.Context, emit func(core.LogLine) error) {
	var wg sync.WaitGroup
	for _, x := range s.State.View().Services {
		if x.Running == 0 || x.Stack == "nexora" {
			continue
		}
		wg.Go(func() {
			err := s.State.Logs(ctx, x.ID, core.LogOptions{Tail: 20, Follow: true}, emit)
			if err != nil && ctx.Err() == nil {
				slog.Warn("logs interrompus", "service", x.Name, "erreur", err)
			}
		})
	}
	wg.Wait()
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
	emit := func(l core.LogLine) error {
		select {
		case lines <- l:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	go func() {
		if id := r.PathValue("id"); id != everyLog {
			ended <- s.State.Logs(ctx, id, core.LogOptions{Tail: tail, Follow: true}, emit)
			return
		}
		s.allLogs(ctx, emit)
		ended <- nil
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
