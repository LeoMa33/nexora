package charts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

const index = `apiVersion: v1
entries:
  # un commentaire
  vieux:
  - version: 1.0.0
    deprecated: true
  site:
  - version: 1.9.0
    appVersion: "2"
    urls:
    - paquets/site-1.9.0.tgz
  - version: 1.10.0
    appVersion: 3.1
    description: |
      Un site
      entries: piège
    urls:
    - paquets/site-1.10.0.tgz
  - version: 2.0.0-rc1
    urls: [paquets/site-2.tgz]
  abri:
    - version: v0.1.0
      urls: ["oci://ailleurs/abri"]
generated: "2026-01-01T00:00:00Z"
`

func pack(files map[string]string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	t := tar.NewWriter(z)
	for name, text := range files {
		_ = t.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(text))})
		_, _ = t.Write([]byte(text))
	}
	t.Close()
	z.Close()
	return b.Bytes()
}

func TestAnswer(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/depot/index.yaml":
			_, _ = w.Write([]byte(index))
		case "/depot/paquets/site-1.10.0.tgz":
			_, _ = w.Write(pack(map[string]string{"site/charts/base/values.yaml": "non: 1", "site/values.yaml": "taille: 2\n"}))
		case "/page/index.yaml":
			_, _ = w.Write([]byte("<html>\n<body>\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	got, err := answer(t.Context(), core.ChartQuery{Repo: s.URL + "/depot/"})
	if err != nil || len(got.Charts) != 2 || got.Charts[0].Name != "abri" {
		t.Fatalf("%+v %v", got, err)
	}
	site := got.Charts[1]
	if v := site.Versions; len(v) != 3 || v[0].Version != "1.10.0" || v[2].Version != "2.0.0-rc1" || !strings.HasPrefix(site.Description, "Un site") {
		t.Fatalf("%+v", site)
	}
	if got, err = answer(t.Context(), core.ChartQuery{Repo: s.URL + "/depot", Chart: "site"}); err != nil || got.Values != "taille: 2\n" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, q := range []core.ChartQuery{{Repo: s.URL}, {Repo: s.URL + "/page"}, {Repo: s.URL + "/depot", Chart: "abri"}, {Repo: s.URL + "/depot", Chart: "site", Version: "9"}} {
		if _, err := answer(t.Context(), q); err == nil {
			t.Errorf("%+v devrait être refusé", q)
		}
	}
}
