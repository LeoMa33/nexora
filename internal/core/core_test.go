package core

import (
	"strings"
	"testing"
	"time"
)

func TestIsSensitive(t *testing.T) {
	cases := map[string]bool{
		"POSTGRES_PASSWORD=x":                                 true,
		"POSTGRES_PASSWORD_FILE=/run/secrets/db":              false,
		"DATABASE_URL=postgres://u:p@db/app":                  true,
		"CALLBACK=https://exemple.fr/?token=abc":              true,
		"TZ=Europe/Paris":                                     false,
		"DB_HOST=base":                                        false,
		"SMTP_PASSWORD=":                                      false,
		"SEED=9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b82": true,
		"DATA=/var/lib/service/avec/un/chemin/tres/long/1":    false,
	}
	for entry, want := range cases {
		v := ParseEnv(entry)
		if v.Hidden != want {
			t.Errorf("%s : masqué=%v, attendu %v", entry, v.Hidden, want)
		}
		if v.Hidden && v.Value != "" {
			t.Errorf("%s : la valeur masquée est renvoyée", entry)
		}
	}
}

func TestInferLinks(t *testing.T) {
	on := func(net string, names ...string) map[string][]string { return map[string][]string{net: names} }
	base := []LinkSource{
		{ID: "web", Names: on("n1", "nuage_web", "nextcloud")},
		{ID: "db", Names: map[string][]string{"n1": {"nuage_db", "db"}, "n3": {"prive"}}, Env: []string{"POSTGRES_USER=nextcloud", "POSTGRES_DB=nextcloud"}},
		{ID: "loin", Names: on("n2", "loin")},
	}
	cases := map[string]int{
		"POSTGRES_HOST=db":                          0,
		"DATABASE_URL=postgres://u:p@db:5432/x?a=b": 5432,
		"DSN=user:pass@tcp(db:3306)/base":           3306,
		"X=Host=db;Port=5432":                       0,
		"REDIS=tasks.nuage_db:6379":                 6379,
	}
	for entry, port := range cases {
		src := append([]LinkSource{}, base...)
		src[0].Env = []string{entry}
		links, _ := InferLinks(src)
		if len(links) != 1 || links[0].From != "web" || links[0].To != "db" || links[0].Port != port {
			t.Errorf("%s : %+v", entry, links)
		}
	}
	for _, entry := range []string{"NAME=db", "HOST=loin", "HOST=prive", "SELF_URL=http://nextcloud", "OVERWRITEHOST=nuage.exemple.fr"} {
		src := append([]LinkSource{}, base...)
		src[0].Env = []string{entry}
		if links, _ := InferLinks(src); len(links) != 0 {
			t.Errorf("%s : lien inattendu %+v", entry, links)
		}
	}
}

func TestMissedLinks(t *testing.T) {
	src := []LinkSource{
		{ID: "api", Stack: "a", Known: []string{"api"}, Names: map[string][]string{"n1": {"api"}}},
		{ID: "a_db", Stack: "a", Known: []string{"db"}, Names: map[string][]string{"n2": {"db"}}},
		{ID: "b_db", Stack: "b", Known: []string{"db", "autre"}, Names: map[string][]string{"n3": {"db", "autre"}}},
		{ID: "c_x", Stack: "c", Known: []string{"x"}},
		{ID: "d_x", Stack: "d", Known: []string{"x"}},
	}
	for entry, want := range map[string]string{
		"DB_HOST=db": "a_db", "DB_HOST=autre": "b_db", "URL=http://x:80": "", "HOSTNAME=autre": "", "SELF_HOST=api": "", "DB_USER=db": "",
	} {
		src[0].Env = []string{entry}
		links, missed := InferLinks(src)
		got := ""
		if len(missed) > 0 {
			got = missed[0].To
		}
		if len(links) != 0 || got != want {
			t.Errorf("%s : %v, %v", entry, links, missed)
		}
	}
}

func TestAddRoutes(t *testing.T) {
	names := func(net, name string) map[string][]string { return map[string][]string{net: {name}} }
	sources := []LinkSource{
		{ID: "npm", Names: names("web", "npm"), Known: []string{"npm"}},
		{ID: "blog", Names: names("web", "blog"), Known: []string{"blog"}},
		{ID: "loin", Names: names("autre", "loin"), Known: []string{"loin"}},
	}
	services := []Service{
		{ID: "ouvert", Ports: []Port{{Published: 8080, Protocol: "tcp"}}},
		{ID: "ferme", Ports: []Port{{Published: 9000, Protocol: "tcp", Local: true}}},
	}
	known := []Link{{From: "npm", To: "blog", Via: "X"}}
	links, missed := AddRoutes(known, nil, []Route{
		{From: "npm", Host: "blog", Port: 80, Entries: []string{"b.fr"}},
		{From: "npm", Host: "blog", Port: 80, Entries: []string{"a.fr", "b.fr"}},
		{From: "npm", Host: "loin", Port: 80, Entries: []string{"c.fr"}},
		{From: "npm", Host: "172.17.0.1", Port: 8080, OnHost: true},
		{From: "npm", Host: "172.17.0.1", Port: 9000, OnHost: true},
		{From: "npm", Host: "exemple.org", Port: 443},
	}, sources, services)
	if len(links) != 2 || links[0].Via != "X" || strings.Join(links[0].Entries, " ") != "a.fr b.fr" || links[1].To != "ouvert" {
		t.Errorf("liens : %+v", links)
	}
	if len(missed) != 1 || missed[0].To != "loin" {
		t.Errorf("impossibles : %+v", missed)
	}
	if known[0].Entries != nil {
		t.Error("les liens d'origine ont changé")
	}
}

func TestReplicasEvaluate(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	loop := []time.Time{ago(5 * time.Second), ago(15 * time.Second)}
	cases := []struct {
		name string
		r    Replicas
		want ServiceState
	}{
		{"complet", Replicas{Desired: 2, Running: 2}, StateOK},
		{"une réplique manque", Replicas{Desired: 2, Running: 1}, StateDegraded},
		{"aucune réplique", Replicas{Desired: 2}, StateDown},
		{"arrêté", Replicas{}, StateStopped},
		{"mise à jour", Replicas{Desired: 2, Running: 1, Updating: true}, StateUpdating},
		{"tâche finie", Replicas{Desired: 1, Completed: 1, Job: true}, StateDone},
		{"tâche en échec", Replicas{Desired: 1, Job: true}, StateDown},
		{"premier démarrage", Replicas{Desired: 1, Launching: 1}, StateStarting},
		{"relance après échec", Replicas{Desired: 1, Launching: 1, Failures: loop}, StateDown},
		{"redémarre en boucle", Replicas{Desired: 1, Running: 1, Failures: loop, LastStart: ago(time.Second)}, StateDegraded},
		{"reparti", Replicas{Desired: 1, Running: 1, Failures: loop, LastStart: ago(2 * time.Minute)}, StateOK},
	}
	for _, c := range cases {
		if got := c.r.Evaluate(now); got != c.want {
			t.Errorf("%s : %s, attendu %s", c.name, got, c.want)
		}
	}
}
