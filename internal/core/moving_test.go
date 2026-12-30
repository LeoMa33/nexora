package core

import "testing"

func TestReaddress(t *testing.T) {
	for value, want := range map[string]string{
		"app_db":      "db",
		"app_db:5432": "db:5432",
		"postgres://app_db:secret@app_db:5432/app_db?x=1": "postgres://app_db:secret@db:5432/app_db?x=1",
		"http://app_db,http://app_db":                     "http://db,http://db",
		"app_db:1,app_db:2,app_db:3":                      "db:1,db:2,db:3",
		"app_db_test":                                     "app_db_test",
		"mon app_db":                                      "mon app_db",
	} {
		if got := Readdress(value, "app_db", "db"); got != want {
			t.Errorf("%s : %s au lieu de %s", value, got, want)
		}
	}
}

func TestKubeSlug(t *testing.T) {
	for name, want := range map[string]string{"Mon_Site.web": "mon-site-web", "2048": "s-2048", "web": "web", "--": "s"} {
		if got := KubeSlug(name); got != want || !ValidKubeName(got) {
			t.Errorf("%s : %s au lieu de %s", name, got, want)
		}
	}
}
