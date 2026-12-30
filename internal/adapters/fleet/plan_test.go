package fleet

import (
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestPortsFor(t *testing.T) {
	published := []core.DraftPort{{Target: 80, Published: 8080, Protocol: "tcp"}, {Target: 51820, Published: 51820, Protocol: "udp"}}
	got, probed := portsFor([]int{80, 51820, 0}, []int{80, 443}, published)
	if !probed || len(got) != 3 || got[0].Target != 80 || got[1].Protocol != "udp" || got[2].Target != 443 {
		t.Fatalf("ports inattendus : %v, sondé %v", got, probed)
	}
	if _, probed := portsFor(nil, []int{9000}, nil); probed {
		t.Fatal("un port seulement annoncé ne prouve pas que le service écoute")
	}
}

func TestInner(t *testing.T) {
	list := []core.Blueprint{{ID: "a", Exposes: []int{80}, Published: []core.DraftPort{{Target: 80, Published: 8080}}}}
	for port, want := range map[int]int{80: 80, 8080: 80, 9000: 9000} {
		if got := inner(list, core.Link{To: "a", Port: port}); got != want {
			t.Errorf("port %d : %d, attendu %d", port, got, want)
		}
	}
}

func TestFilesNames(t *testing.T) {
	list := []core.Blueprint{
		{Stack: "club", Secrets: []core.BlueFile{{ID: "1", Name: "club_passe"}}},
		{Stack: "site", Secrets: []core.BlueFile{{ID: "1", Name: "club_passe"}, {ID: "2", Name: "site_passe"}}},
	}
	got := files(list, func(b core.Blueprint) []core.BlueFile { return b.Secrets })
	if len(got) != 2 || got[0].to != "passe" || got[1].to != "site-passe" {
		t.Fatalf("noms inattendus : %+v", got)
	}
}

func TestSnapshotIsApart(t *testing.T) {
	m := core.Move{Services: []core.MoveService{{Name: "a"}}}
	seen := snapshot(m)
	m.Services[0].Name = "b"
	if seen.Services[0].Name != "a" {
		t.Fatal("l'écran lit une liste que le travail modifie")
	}
}

func TestAim(t *testing.T) {
	tr := transfer{order: core.MoveOrder{Space: "web"}}
	moved := map[string]string{"npm": "app", "site": "site"}
	for _, c := range []struct {
		service, name, host string
		port                int
		to                  string
	}{
		{"npm", "npm_app", "npm_app", 81, "127.0.0.1"},
		{"site", "club_site", "club_site", 80, "site.web.svc.cluster.local"},
		{"forge", "outils_forge", "outils_forge", 22, "outils-forge.web.svc.cluster.local"},
		{"forge", "outils_forge", "outils_forge", 3000, "outils-forge-3000.web.svc.cluster.local"},
		{"forge", "outils_forge", "forge", 3000, "outils-forge-3000.web.svc.cluster.local"}, // le même passage
		{"autre", "x_app", "app", 80, "x-app.web.svc.cluster.local"},                        // « app » est pris par NPM
	} {
		if got := tr.aim("npm", core.MoveTurn{Service: c.service, Name: c.name, Host: c.host, Port: c.port}, moved); got.To != c.to || got.ToPort != c.port {
			t.Errorf("%s:%d devient %s", c.host, c.port, got.To)
		}
	}
	if len(tr.calls) != 3 {
		t.Errorf("%d passages", len(tr.calls))
	}
}
