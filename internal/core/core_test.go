package core

import (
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
	net := []string{"n1"}
	base := []LinkSource{
		{ID: "web", Names: []string{"nuage_web", "nextcloud"}, Networks: net},
		{ID: "db", Names: []string{"nuage_db", "db"}, Networks: net, Env: []string{"POSTGRES_USER=nextcloud", "POSTGRES_DB=nextcloud"}},
		{ID: "loin", Names: []string{"loin"}, Networks: []string{"n2"}},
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
		links := InferLinks(src)
		if len(links) != 1 || links[0].From != "web" || links[0].To != "db" || links[0].Port != port {
			t.Errorf("%s : %+v", entry, links)
		}
	}
	for _, entry := range []string{"NAME=db", "HOST=loin", "SELF_URL=http://nextcloud", "OVERWRITEHOST=nuage.exemple.fr"} {
		src := append([]LinkSource{}, base...)
		src[0].Env = []string{entry}
		if links := InferLinks(src); len(links) != 0 {
			t.Errorf("%s : lien inattendu %+v", entry, links)
		}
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
