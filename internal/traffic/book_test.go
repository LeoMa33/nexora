package traffic

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestBook(t *testing.T) {
	b, now := New(), time.Now()
	req := func(id, parent, from, to, path string, code int) core.Request {
		return core.Request{ID: id, Parent: parent, From: from, To: to, Path: path, Method: "GET", Host: "boutique.exemple.fr", Protocol: core.ProtoHTTP, Code: code, Failed: code >= 500, At: now.Add(-30 * time.Second), Took: 10, Public: from == "npm"}
	}
	delays := make([]int, core.DelaySlots)
	delays[4] = 10
	news := b.Add(core.Traffic{Seconds: 2, Kept: 1,
		Flows: []core.Flow{
			{From: "", To: "npm", Port: 443, Opened: 3, Sent: 100, Received: 900},
			{From: "npm", To: "web", Port: 80, Protocol: core.ProtoHTTP, Requests: 10, Errors: 1, Public: 10, Delays: delays},
		},
		Requests: []core.Request{req("b", "a", "web", "api", "/prix", 500), req("a", "", "npm", "web", "/panier", 200), req("c", "", "npm", "web", "/", 200)},
	}, now)
	if !news || b.Add(core.Traffic{Seconds: 2, Kept: 1}, now) {
		t.Error("un lien nouveau n'est signalé qu'une fois")
	}
	live := b.Live(now)
	if !live.On || len(live.Links) != 2 {
		t.Fatalf("%+v", live)
	}
	if in := live.Links[0]; in.To != "npm" || in.PerMinute != 300 || in.Bytes != 500 {
		t.Errorf("les visiteurs chiffrés se comptent à la sortie du proxy : %+v", in)
	}
	if l := live.Links[1]; l.Errors != 1 || l.Median != 12 || l.Slow < 15 {
		t.Errorf("durées fausses : %+v", l)
	}
	rows := b.Rows(Filter{Limit: 10}, now)
	if len(rows) != 2 || rows[1].ID != "a" || !slices.Equal(rows[1].Route, []string{"", "npm", "web", "api"}) || rows[1].Path != "/panier" {
		t.Errorf("%+v", rows)
	}
	if rows = b.Rows(Filter{Limit: 10, Failed: true}, now); len(rows) != 1 || rows[0].ID != "a" {
		t.Errorf("une requête dont une étape échoue est une erreur : %+v", rows)
	}
	if rows = b.Rows(Filter{Limit: 10, Service: "api"}, now); len(rows) != 1 {
		t.Errorf("%+v", rows)
	}
	if trail, ok := b.Trail("a"); !ok || len(trail.Steps) != 2 {
		t.Errorf("%+v", trail)
	}
	b.Add(core.Traffic{Seconds: 2, Flows: []core.Flow{{To: "npm", Port: 80, Protocol: core.ProtoHTTP, Requests: 10}}}, now)
	for _, l := range b.Live(now).Links {
		if l.To == "npm" && l.Port == 443 && l.Requests != 0 {
			t.Errorf("une requête reçue en clair est comptée deux fois : %+v", l)
		}
	}
	if b.Live(now.Add(time.Minute)).On {
		t.Error("une mesure muette est arrêtée")
	}
}

func TestBookForgetsErrorsLast(t *testing.T) {
	b, now := New(), time.Now()
	list := []core.Request{}
	for i := range requests + 500 {
		list = append(list, core.Request{ID: fmt.Sprint(i), Protocol: core.ProtoHTTP, Failed: i < 100})
	}
	b.Add(core.Traffic{Requests: list}, now)
	if len(b.list) != requests || b.list[99].ID != "99" || b.list[100].ID != "600" {
		t.Errorf("%d gardées, la 101e est %s", len(b.list), b.list[100].ID)
	}
}
