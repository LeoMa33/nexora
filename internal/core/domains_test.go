package core

import "testing"

func TestDomainOrderCheck(t *testing.T) {
	ok := DomainOrder{Names: []string{" App.Exemple.fr", "app.exemple.fr"}, Port: 80, Scheme: "http", Certificate: NewCertificate}
	if err := ok.Check(); err != nil || len(ok.Names) != 1 || ok.Names[0] != "app.exemple.fr" {
		t.Fatalf("%v %v", ok.Names, err)
	}
	for name, o := range map[string]DomainOrder{
		"adresse complète": {Names: []string{"https://app.exemple.fr"}, Port: 80, Scheme: "http"},
		"injection":        {Names: []string{"a.fr; } server {"}, Port: 80, Scheme: "http"},
		"joker":            {Names: []string{"*.exemple.fr"}, Port: 80, Scheme: "http", Certificate: NewCertificate},
		"port":             {Names: []string{"a.fr"}, Scheme: "http"},
		"schéma":           {Names: []string{"a.fr"}, Port: 80, Scheme: "file"},
		"aucun":            {Port: 80, Scheme: "http"},
	} {
		if o.Check() == nil {
			t.Errorf("%s : accepté", name)
		}
	}
}

func TestHostForPrefersANameThatOnlyMeansTheTarget(t *testing.T) {
	names := func(n ...string) map[string][]string { return map[string][]string{"web": n} }
	npm := LinkSource{ID: "npm", Names: names("npm_app", "app")}
	a := LinkSource{ID: "a", Names: names("a_site", "site")}
	b := LinkSource{ID: "b", Names: names("site", "b-site-1")}
	alone := LinkSource{ID: "c", Names: map[string][]string{"prive": {"c_api"}}}
	all := []LinkSource{npm, a, b, alone}
	for to, want := range map[string]string{"a": "a_site", "b": "b-site-1", "c": ""} {
		if got := HostFor("npm", to, to+"_site", all); got != want {
			t.Errorf("%s : %q au lieu de %q", to, got, want)
		}
	}
	if TargetOf("npm", "a_site", all) != "a" {
		t.Error("cible non reconnue")
	}
}
