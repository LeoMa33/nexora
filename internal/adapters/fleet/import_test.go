package fleet

import (
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestPlannedHidesSecretsAndSaysWhatChanges(t *testing.T) {
	p := part{
		from: core.Blueprint{Short: "site", Published: []core.DraftPort{{Target: 80, Published: 8080}}},
		draft: core.Draft{Name: "site", Env: []core.EnvVar{{Name: "DB_PASSWORD", Value: "tres-secret"}, {Name: "MODE", Value: "prod"}},
			Mounts: []core.Mount{{Type: "volume", Source: "pages"}}},
	}
	got := planned(p, nil, "", []core.MoveCall{{From: "site", To: "nuage_cache", Host: "nuage-cache", Port: 6379}})
	if got.Draft.Networks == nil || got.Draft.Command == nil || !got.Draft.Env[0].Hidden || got.Draft.Env[0].Value != "" || got.Draft.Env[1].Value != "prod" {
		t.Fatalf("variables : %+v", got.Draft.Env)
	}
	if p.draft.Env[0].Value != "tres-secret" {
		t.Fatal("le service à créer a perdu sa valeur")
	}
	all := strings.Join(got.Notes, "\n")
	for _, want := range []string{"Port 8080", "nuage-cache:6379", "pages commence vide"} {
		if !strings.Contains(all, want) {
			t.Errorf("remarque absente : %s dans %s", want, all)
		}
	}
}
