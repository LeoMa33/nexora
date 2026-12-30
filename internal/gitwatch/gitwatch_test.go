package gitwatch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
)

const one, two = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"moi/app":                               "https://github.com/moi/app.git",
		"https://github.com/moi/app/tree/main":  "https://github.com/moi/app.git",
		"git@github.com:moi/app.git":            "https://github.com/moi/app.git",
		"gitlab.exemple.fr/equipe/sous/app.git": "https://gitlab.exemple.fr/equipe/sous/app.git",
		"http://git.exemple.fr/moi/app":         "",
		"https://jeton@github.com/moi/app":      "",
		"https://github.com/moi":                "",
	} {
		if got, err := Clean(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%s : %q, %v", in, got, err)
		}
	}
}

func TestHead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pass, _ := r.BasicAuth(); pass != "bon" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/moi/app.git/git-upload-pack" || r.Header.Get("Git-Protocol") != "version=2" || !strings.HasPrefix(string(body), "0014command=ls-refs\n0001") {
			t.Errorf("%s %q", r.URL.Path, body)
		}
		// Le préfixe demandé ramène aussi « main-2 ».
		_, _ = io.WriteString(w, packet(two+" refs/heads/main-2\n")+packet(one+" refs/heads/main\n")+"0000")
	}))
	defer srv.Close()
	q := core.GitQuery{Address: srv.URL + "/moi/app.git", Branch: "main", Token: "bon"}
	if sha, err := head(t.Context(), srv.Client(), q); err != nil || sha != one {
		t.Errorf("%q, %v", sha, err)
	}
	q.Branch = "autre"
	if _, err := head(t.Context(), srv.Client(), q); err == nil {
		t.Error("branche inconnue acceptée")
	}
	q.Token = ""
	if _, err := head(t.Context(), srv.Client(), q); err == nil || !strings.Contains(err.Error(), "privé") {
		t.Error(err)
	}
}

type infra struct {
	service core.Service
	answer  core.GitAnswer
	token   string
	orders  []core.DraftOrder
	err     error
}

func (f *infra) View() state.View {
	return state.View{Ready: true, Online: true, Services: []core.Service{f.service}}
}
func (f *infra) AskGit(_ context.Context, q []core.GitQuery) ([]core.GitAnswer, error) {
	f.token = q[0].Token
	return []core.GitAnswer{f.answer}, nil
}
func (f *infra) Draft(context.Context, string) (core.Draft, error) {
	return core.Draft{Image: f.service.Image}, nil
}
func (f *infra) UpdateService(_ context.Context, _ string, o core.DraftOrder) error {
	f.orders = append(f.orders, o)
	return f.err
}

func TestFollow(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seal, err := auth.NewSealer(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &infra{service: core.Service{ID: "s", Name: "app", Orchestrator: core.KindSwarm, Image: "ghcr.io/moi/app:main", Digest: "sha256:a"},
		answer: core.GitAnswer{Commit: core.Commit{Sha: one, Title: "Premier"}, Image: "ghcr.io/moi/app:main", Digest: "sha256:a", Revision: one}}
	told := []string{}
	k := &Keeper{Store: st, Seal: seal, Infra: f, For: func(context.Context, string) (*core.RegistryAuth, error) { return nil, nil },
		Alert: func(_ context.Context, title, _ string, _ bool) { told = append(told, title) }, Record: func(context.Context, string, string) {}}
	rule := Rule{Address: "moi/app", Branch: "main", Service: "app", Orchestrator: core.KindSwarm, Follow: "main"}
	id, err := k.Save(t.Context(), "", rule, "secret", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Save(t.Context(), "", rule, "", false); err == nil {
		t.Error("deux dépôts pour un même service")
	}
	check := func(want Status) GitLink {
		t.Helper()
		if err := k.Check(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		list, _ := k.List(t.Context())
		if list[0].Status != want {
			t.Fatalf("%s au lieu de %s : %s", list[0].Status, want, list[0].Text)
		}
		return list[0]
	}
	if l := check(Fresh); f.token != "secret" || !l.Private || l.Commit.Title != "Premier" {
		t.Errorf("%q %+v", f.token, l)
	}
	f.answer.Commit = core.Commit{Sha: two}
	check(Waiting)
	f.answer.Digest, f.answer.Revision = "sha256:b", two
	check(Ready)
	check(Ready)
	if len(told) != 1 || len(f.orders) != 0 {
		t.Errorf("une seule alerte, aucun déploiement : %v %v", told, f.orders)
	}
	if err := k.Deploy(t.Context(), id); err != nil || len(f.orders) != 1 || !f.orders[0].Draft.Refresh || !f.orders[0].Draft.AutoRollback {
		t.Fatalf("%v %+v", err, f.orders)
	}
	check(Deploying)
	f.service.Digest = "sha256:b"
	check(Fresh)

	// Sans accord à donner, chaque version n'est essayée qu'une fois.
	rule.Auto = true
	if _, err := k.Save(t.Context(), id, rule, "", false); err != nil {
		t.Fatal(err)
	}
	f.answer.Digest = "sha256:c"
	check(Deploying)
	_ = k.change(t.Context(), func(l []saved) ([]saved, error) { l[0].Done = time.Now().Add(-time.Hour); return l, nil })
	check(Failed)
	if len(f.orders) != 2 || f.token != "secret" {
		t.Errorf("%d déploiements, jeton %q", len(f.orders), f.token)
	}

	// Une étiquette par envoi : l'image change de nom.
	rule.Follow, f.answer.Image = core.EachPush, ""
	if _, err := k.Save(t.Context(), id, rule, "", true); err != nil {
		t.Fatal(err)
	}
	check(Waiting)
	f.answer.Image = "ghcr.io/moi/app:sha-2222222"
	check(Deploying)
	if o := f.orders[2].Draft; o.Image != f.answer.Image || o.Refresh || f.token != "" {
		t.Errorf("%+v %q", o, f.token)
	}
}
