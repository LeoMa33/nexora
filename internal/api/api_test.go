package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/store"
)

func handler(t *testing.T) http.Handler {
	t.Helper()
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seal, err := auth.NewSealer(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"index.html": {Data: []byte("page")}, "assets/a.js": {Data: []byte("js")}}
	return (&Server{Auth: auth.New(st, seal), Web: files, Version: "test"}).Handler()
}

func TestAccess(t *testing.T) {
	h := handler(t)
	for _, c := range []struct {
		name, method, host, path, origin string
		want                             int
	}{
		{"page", "GET", "localhost:7600", "/services", "", 200},
		{"fichier absent", "GET", "localhost:7600", "/assets/absent.js", "", 404},
		{"état de la session", "GET", "localhost:7600", "/api/session", "", 200},
		{"vue sans session", "GET", "localhost:7600", "/api/view", "", 401},
		{"flux sans session", "GET", "localhost:7600", "/api/stream", "", 401},
		{"logs sans session", "GET", "localhost:7600", "/api/services/x/logs", "", 401},
		{"chemin contourné", "GET", "localhost:7600", "/api//view", "", 401},
		{"route inconnue sans session", "GET", "localhost:7600", "/api/rien", "", 401},
		{"nom d'hôte inconnu", "GET", "pirate.example", "/api/session", "", 421},
		{"écriture depuis un autre site", "POST", "localhost:7600", "/api/login", "https://pirate.example", 403},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
			r.Host = c.host
			r.Header.Set("Content-Type", "application/json")
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("attendu %d, reçu %d : %s", c.want, w.Code, w.Body)
			}
			if c.want != 421 && w.Header().Get("Content-Security-Policy") == "" {
				t.Fatal("en-têtes de sécurité absents")
			}
		})
	}
}
