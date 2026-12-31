package state

import (
	"context"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestTrialGuards(t *testing.T) {
	s := New(func(context.Context) ([]string, error) { return nil, nil }, nil)
	copied := core.Service{ID: "b", Name: "web" + core.TrialSuffix, Trial: &core.Trial{Of: "a", Mode: core.TrialCanary, Step: core.TrialRunning, Share: 25}}
	s.view.Services = []core.Service{{ID: "a", Name: "web"}, copied}

	if x, ok := trialOn(s.View().Services, "a"); !ok || x.ID != "b" {
		t.Fatalf("l'essai de web est introuvable : %+v", x)
	}
	if _, ok := trialOn(s.View().Services, "b"); ok {
		t.Error("la copie n'a pas d'essai à elle")
	}
	ctx := t.Context()
	if err := s.ShareTrial(ctx, "a", 10); err == nil {
		t.Error("le service d'origine n'est pas un essai")
	}
	// Sans réplique, la nouvelle version ne reçoit personne.
	if err := s.ShareTrial(ctx, "b", 50); err == nil {
		t.Error("une version arrêtée ne doit recevoir aucun visiteur")
	}
	for _, id := range []string{"a", "b"} {
		if done, err := s.guardTrial(ctx, id, core.ServiceOrder{Action: core.ActionStop}); err == nil || done {
			t.Errorf("arrêter %s pendant l'essai doit être refusé", id)
		}
	}
}
