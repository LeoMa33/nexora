package registry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestSort(t *testing.T) {
	tags := []string{"alpine", "16.2-alpine", "9", "16", "sha-1234", "latest", "16.10", "v17.1", "19beta1", "16.2", "202612301530ab"}
	Sort(tags)
	want := []string{"latest", "v17.1", "16.10", "16.2", "16.2-alpine", "16", "9", "19beta1", "alpine", "sha-1234", "202612301530ab"}
	if !slices.Equal(tags, want) {
		t.Errorf("obtenu %v", tags)
	}
}

func TestVersionsPrivees(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			user, pass, _ := r.BasicAuth()
			if user != "moi" || pass != "ouvre" || r.URL.Query().Get("scope") != "repository:app/web:pull" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"token":"jeton"}`)
		case r.Header.Get("Authorization") != "Bearer jeton":
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="x",scope="repository:app/web:pull"`, srv.URL))
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Query().Get("last") == "":
			w.Header().Set("Link", `</v2/app/web/tags/list?last=1.0>; rel="next"`)
			fmt.Fprint(w, `{"tags":["1.0"]}`)
		case r.URL.Query().Get("last") == "1.0":
			fmt.Fprint(w, `{"tags":["2.0"]}`)
		}
	}))
	defer srv.Close()
	image := strings.TrimPrefix(srv.URL, "https://") + "/app/web:1.0"
	v, err := Versions(context.Background(), srv.Client(), core.ImageQuery{Image: image, Auth: &core.RegistryAuth{Username: "moi", Password: "ouvre"}})
	if err != nil || !slices.Equal(v.Versions, []string{"2.0", "1.0"}) {
		t.Fatal(v, err)
	}
	if _, err := Versions(context.Background(), srv.Client(), core.ImageQuery{Image: image}); err == nil {
		t.Error("une image privée doit être refusée sans identifiants")
	}
}

// Une page suivante sur un autre serveur recevrait les identifiants.
func TestPageSuivanteAilleurs(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `<https://ailleurs.exemple/v2/>; rel="next"`)
		fmt.Fprint(w, `{"tags":["1.0"]}`)
	}))
	defer srv.Close()
	if _, err := Versions(context.Background(), srv.Client(), core.ImageQuery{Image: strings.TrimPrefix(srv.URL, "https://") + "/a/b"}); err == nil {
		t.Error("le registre a pu renvoyer vers un autre serveur")
	}
}

func TestHost(t *testing.T) {
	for image, want := range map[string]string{"postgres:16": Hub, "moi/app": Hub, "ghcr.io/a/b:1": "ghcr.io", "reg.local:5000/x": "reg.local:5000"} {
		if got, err := HostOf(image); err != nil || got != want {
			t.Errorf("%s : %s %v", image, got, err)
		}
	}
	if Clean("https://hub.docker.com/r/x") != Hub || Clean("GHCR.io/moi") != "ghcr.io" {
		t.Error("adresse mal nettoyée")
	}
}
