package core

import "testing"

func TestDraftCheck(t *testing.T) {
	ok := Draft{Name: "web", Stack: "site", Image: "nginx:1.29"}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for why, change := range map[string]func(*Draft){
		"nom vide":            func(d *Draft) { d.Name, d.Stack = "", "" },
		"nom avec espace":     func(d *Draft) { d.Name = "mon site" },
		"nom de Nexora":       func(d *Draft) { d.Stack = "nexora" },
		"volume de Nexora":    func(d *Draft) { d.Mounts = []Mount{{Type: "volume", Source: "nexora_donnees", Target: "/x"}} },
		"secret de Nexora":    func(d *Draft) { d.Secrets = []DraftFile{{Name: "nexora_cle", Path: "/x"}} },
		"chemin relatif":      func(d *Draft) { d.Mounts = []Mount{{Type: "bind", Source: "../etc", Target: "/x"}} },
		"variable en double":  func(d *Draft) { d.Env = []EnvVar{{Name: "A"}, {Name: "A"}} },
		"variable mal nommée": func(d *Draft) { d.Env = []EnvVar{{Name: "A=B"}} },
	} {
		d := ok
		change(&d)
		if d.Check() == nil {
			t.Errorf("accepté : %s", why)
		}
	}
}
