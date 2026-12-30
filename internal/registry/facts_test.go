package registry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/distribution/reference"
)

func TestFactsFollowsTheServerPlatform(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/equipe/site/manifests/{ref}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("ref") {
		case "1.2":
			fmt.Fprintf(w, `{"manifests":[{"digest":"sha256:autre","platform":{"os":"linux","architecture":"s390x"}},{"digest":"sha256:ici","platform":{"os":"linux","architecture":%q}}]}`, runtime.GOARCH)
		case "sha256:ici":
			fmt.Fprint(w, `{"config":{"digest":"sha256:reglages"}}`)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /v2/equipe/site/blobs/sha256:reglages", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"config":{"ExposedPorts":{"8080/tcp":{},"53/udp":{},"80":{}},"Healthcheck":{"Test":["CMD","curl","localhost"],"Interval":5000000000}}}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	s := &session{client: server.Client()}
	got, err := factsAt(t.Context(), s, server.URL+"/v2/equipe/site", "1.2")
	if err != nil || !slices.Equal(got.Ports, []int{80, 8080}) || got.Health == nil || got.Health.Interval != 5*time.Second {
		t.Fatalf("lu : %+v, %v", got, err)
	}
	if _, err := factsAt(t.Context(), s, server.URL+"/v2/equipe/site", "absente"); err == nil {
		t.Fatal("une version absente doit être signalée")
	}
}

func TestRefOf(t *testing.T) {
	for image, want := range map[string]string{
		"nginx": "latest", "ghcr.io/a/b:1.2": "1.2",
		"nginx:1@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	} {
		n, err := reference.ParseNormalizedNamed(image)
		if err != nil {
			t.Fatal(err)
		}
		if got := refOf(n); got != want {
			t.Errorf("%s : %s, attendu %s", image, got, want)
		}
	}
}
