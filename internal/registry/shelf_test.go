package registry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

// fake est un GitHub et un registre réduits à ce que Nexora leur demande.
type fake struct {
	sync.Mutex
	blobs    map[string]string // empreinte → contenu
	versions []ghVersion
	scopes   string
	dropped  []string
}

func (f *fake) add(id int64, content string, tags ...string) string {
	d := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(content)))
	f.blobs[d] = content
	v := ghVersion{ID: id, Name: d}
	v.Metadata.Container.Tags = tags
	f.versions = append(f.versions, v)
	return d
}

func image(layer string, size int) string {
	return fmt.Sprintf(`{"config":{"digest":"sha256:c%s","size":1},"layers":[{"digest":"sha256:%s","size":%d}]}`, layer, layer, size)
}

func index(digests ...string) string {
	list := []string{}
	for i, d := range digests {
		list = append(list, fmt.Sprintf(`{"digest":"%s","platform":{"architecture":"%s","os":"linux"}}`, d, []string{"amd64", "arm64", "unknown"}[i]))
	}
	return `{"manifests":[` + strings.Join(list, ",") + `]}`
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	const base = "/user/packages/container/app/versions"
	switch p := r.URL.Path; {
	case p == "/user":
		w.Header().Set("X-OAuth-Scopes", f.scopes)
		fmt.Fprint(w, `{"login":"Moi"}`)
	case p == "/user/orgs":
		fmt.Fprint(w, `[]`)
	case p == "/user/packages":
		fmt.Fprint(w, `[{"name":"app","visibility":"private","version_count":3,"owner":{"login":"Moi"}}]`)
	case p == base && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(f.versions)
	case strings.HasPrefix(p, base+"/") && r.Method == http.MethodDelete:
		f.dropped = append(f.dropped, strings.TrimPrefix(p, base+"/"))
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(p, "/tags/list"):
		fmt.Fprint(w, `{"tags":[]}`)
	case strings.Contains(p, "/manifests/"):
		if b, ok := f.blobs[p[strings.LastIndex(p, "/")+1:]]; ok {
			fmt.Fprint(w, b)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func setup(t *testing.T) (*fake, *shelf) {
	f := &fake{blobs: map[string]string{}, scopes: "read:packages, delete:packages"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &shelf{client: srv.Client(), auth: core.RegistryAuth{Host: github, Username: "moi", Password: "x"}, api: srv.URL, base: srv.URL}
}

func TestGitHub(t *testing.T) {
	f, s := setup(t)
	shared := f.add(1, image("a", 10))
	old := f.add(2, image("b", 20))
	fresh := f.add(3, image("d", 30))
	f.add(4, index(shared, old), "1.0")
	last := f.add(5, index(shared, fresh), "latest", "2.0")
	f.add(6, image("e", 5)) // sans étiquette et sans parent
	ctx := context.Background()

	look := s.answer(ctx, core.ShelfQuery{Action: "look"})
	if look.Refused != "" || len(look.Shelf.Repos) != 1 || look.Shelf.Repos[0].Path != "moi/app" || !slices.Contains(look.Shelf.Rights, "supprimer") {
		t.Fatalf("liste : %+v", look)
	}
	page := s.answer(ctx, core.ShelfQuery{Action: "versions", Repo: "moi/app"}).Page
	if len(page.Versions) != 3 || !page.CanDelete {
		t.Fatalf("versions : %+v", page)
	}
	i := slices.IndexFunc(page.Versions, func(v core.ShelfVersion) bool { return v.Digest == last })
	if v := page.Versions[i]; v.Size != 42 || !slices.Equal(v.Platforms, []string{"linux/amd64", "linux/arm64"}) || !slices.Equal(v.Tags, []string{"latest", "2.0"}) {
		t.Errorf("dernière : %+v", v)
	}

	if a := s.answer(ctx, core.ShelfQuery{Action: "delete", Repo: "moi/app", IDs: []string{"4", "5"}, Keep: []string{fresh}}); a.Refused == "" || len(f.dropped) > 0 {
		t.Errorf("une version utilisée est supprimée : %+v %v", a, f.dropped)
	}
	a := s.answer(ctx, core.ShelfQuery{Action: "delete", Repo: "moi/app", IDs: []string{"4"}, Keep: []string{last}})
	if a.Refused != "" || !slices.Equal(f.dropped, []string{"4", "2"}) {
		t.Errorf("suppression : %+v %v", a, f.dropped)
	}
}

// Une version illisible peut être la dernière à dépendre d'une autre.
func TestGitHubDoubt(t *testing.T) {
	f, s := setup(t)
	d := f.add(1, image("a", 10), "1.0")
	delete(f.blobs, d)
	if p := s.answer(context.Background(), core.ShelfQuery{Action: "versions", Repo: "moi/app"}).Page; p.CanDelete || p.Note == "" {
		t.Errorf("%+v", p)
	}
	f, s = setup(t)
	f.scopes = "read:packages"
	f.add(1, image("a", 10), "1.0")
	if p := s.answer(context.Background(), core.ShelfQuery{Action: "versions", Repo: "moi/app"}).Page; p.CanDelete || !strings.Contains(p.Note, "delete:packages") {
		t.Errorf("%+v", p)
	}
}

func TestSignaturesFollowTheirImage(t *testing.T) {
	f, s := setup(t)
	d := f.add(1, image("a", 10), "1.0")
	f.add(2, image("s", 1), "sha256-"+strings.TrimPrefix(d, "sha256:")+".sig")
	p := s.answer(context.Background(), core.ShelfQuery{Action: "versions", Repo: "moi/app"}).Page
	if len(p.Versions) != 1 || len(p.Versions[0].Parts) != 1 {
		t.Errorf("%+v", p)
	}
}

func TestLabel(t *testing.T) {
	for want, v := range map[string]core.ShelfVersion{"1.0": {Tags: []string{"1.0"}}, "abcdef012345": {Digest: "sha256:abcdef0123456789"}, "ab": {Digest: "sha256:ab"}, "": {}} {
		if got := label(v); got != want {
			t.Errorf("%q au lieu de %q", got, want)
		}
	}
}

func TestLookMarksEmptyNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answers := map[string]string{
			"/v2/": "{}", "/v2/_catalog": `{"repositories":["cours/fini","equipe/site","equipe/ferme"]}`,
			"/v2/cours/fini/tags/list": `{"tags":[]}`, "/v2/equipe/site/tags/list": `{"tags":["1"]}`,
		}
		if text, ok := answers[r.URL.Path]; ok {
			_, _ = w.Write([]byte(text))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	var out core.RegistryShelf
	if err := (&shelf{client: srv.Client(), base: srv.URL}).lookCatalog(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false} { // sans réponse, ne rien affirmer
		if out.Repos[i].Empty != want {
			t.Errorf("%s : %v", out.Repos[i].Path, out.Repos[i].Empty)
		}
	}
}
