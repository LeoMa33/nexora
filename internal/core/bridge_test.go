package core

import "testing"

func TestBridge(t *testing.T) {
	docker := []LinkSource{
		{ID: "npm", Names: map[string][]string{"web": {"npm"}}},
		{ID: "app", Names: map[string][]string{"web": {"app"}}, Env: []string{"DB_HOST=10.43.0.9:5432", "AUTRE=http://10.43.0.9:81", "LOIN=http://10.9.9.9", "PUBLIC=http://203.0.113.4"}},
		{ID: "clos", Names: map[string][]string{"prive": {"clos"}}, Env: []string{"DB_HOST=10.43.0.9:5432"}},
	}
	calls := AddressCalls(docker)
	if len(calls) != 4 {
		t.Fatal(calls)
	}
	k := Kube{
		Doors: []KubeDoor{{Service: "kbase", Host: "10.43.0.9", Port: 5432}},
		Links: []Link{{From: "kapp", To: PassageLink("vitrine/base")}, {From: "kapp", To: PassageLink("vitrine/partie")}, {From: "kapp", To: "kbase"}},
	}
	passages := []Passage{{ID: "vitrine/base", To: "app"}, {ID: "vitrine/partie"}}
	near := map[string]bool{"npm": true, "app": true}
	dir, links, missed := Bridge(docker, calls, k, passages, near)
	has := func(list []Link, from, to string) bool {
		for _, l := range list {
			if l.From == from && l.To == to {
				return true
			}
		}
		return false
	}
	if len(links) != 3 || !has(links, "app", "kbase") || !has(links, "kapp", "app") || !has(links, "kapp", "kbase") {
		t.Error("liens :", links)
	}
	// Un service enfermé dans un réseau interne ne sort pas vers Kubernetes.
	if !has(missed, "clos", "kbase") {
		t.Error("appels impossibles :", missed)
	}
	if TargetOf("npm", "10.43.0.9", dir) != "kbase" {
		t.Error("NPM ne reconnaît pas l'adresse d'un service Kubernetes")
	}
	routed, _ := AddRoutes(nil, nil, []Route{{From: "npm", Host: "10.43.0.9", Port: 5432, Entries: []string{"base.exemple.cloud"}}}, dir, nil)
	if !has(routed, "npm", "kbase") {
		t.Error("domaine :", routed)
	}
	if _, ok := docker[0].Names[KubeNet]; ok {
		t.Error("l'annuaire de l'agent a été modifié")
	}
}

func TestPassageName(t *testing.T) {
	for name, ok := range map[string]bool{"base": true, "nuage-db": true, "1base": false, "Base": false, "base_db": false, "": false, "a-": false} {
		if err := (PassageOrder{Name: name}).Check(); (err == nil) != ok {
			t.Errorf("%q : %v", name, err)
		}
	}
}
