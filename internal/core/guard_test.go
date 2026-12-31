package core

import (
	"slices"
	"testing"
)

func TestCheckOutlets(t *testing.T) {
	got, err := CheckOutlets([]Outlet{{" API.Exemple.com. ", 443}, {"api.exemple.com", 443}, {"203.0.113.4", 0}})
	if err != nil || !slices.Equal(got, []Outlet{{"api.exemple.com", 443}, {"203.0.113.4", 0}}) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"https://api.exemple.com", "exemple", "a b.com", "*.exemple.com", ""} {
		if _, err := CheckOutlets([]Outlet{{bad, 0}}); err == nil {
			t.Errorf("%q devait être refusée", bad)
		}
	}
}

func TestFillCalls(t *testing.T) {
	services := []Service{{ID: "a"}, {ID: "b"}}
	FillCalls(services, []LinkSource{
		{ID: "a", Env: []string{
			"API_URL=https://api.exemple.com/v1", "MAILER=smtp://u:p@mail.exemple.org:587", "DB=postgres://u:p@base:5432/x",
			"ALLOWED_HOSTS=site.exemple.net", "PRIVATE=http://10.0.0.4:80", "SELF=https://chez-moi.exemple.net",
			"FILE=/etc/app/config.json",
		}},
		{ID: "b", Known: []string{"chez-moi.exemple.net"}},
	})
	if want := []Outlet{{"api.exemple.com", 443}, {"mail.exemple.org", 587}}; !slices.Equal(services[0].Calls, want) {
		t.Fatalf("%v, attendu %v", services[0].Calls, want)
	}
}

func TestFilter(t *testing.T) {
	only := func(list ...Caller) *Callers { return &Callers{Only: true, List: list} }
	services := []Service{
		{ID: "web", Name: "s/web", Orchestrator: KindKubernetes},
		{ID: "npm", Name: "npm", Orchestrator: KindSwarm},
		{ID: "api", Name: "s/api", Orchestrator: KindKubernetes, Callers: only(Caller{Service: "s/web", Ports: []int{8080}})},
	}
	doors := []KubeDoor{{Service: "api", Port: 80, Target: 8080}, {Service: "api", Port: 9000, Target: 9000}}
	links := []Link{{From: "web", To: "api", Port: 80}, {From: "npm", To: "api", Port: 80}, {From: "api", To: "web", Port: 1}}
	ok, missed := Filter(links, nil, services, doors)
	if len(ok) != 2 || len(missed) != 1 || missed[0].From != "npm" || missed[0].Why != MissedByFilter {
		t.Fatal(ok, missed)
	}
	if ok, _ = Filter([]Link{{From: "web", To: "api", Port: 9000}}, nil, services, doors); len(ok) != 0 {
		t.Fatal("un port hors de la liste est passé")
	}
}
