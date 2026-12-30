package swarm

import (
	"context"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func replicated(n uint64) *swarm.Service {
	return &swarm.Service{Spec: swarm.ServiceSpec{Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &n}}}}
}

func TestScaleRetientLesRepliques(t *testing.T) {
	s := replicated(3)
	if changed, err := scale(s, 0); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if *s.Spec.Mode.Replicated.Replicas != 0 || s.Spec.Labels[labelReplicas] != "3" {
		t.Fatalf("arrêt : %v", s.Spec.Labels)
	}
	// Arrêter deux fois ne doit pas oublier les trois répliques.
	if changed, _ := scale(s, 0); changed || s.Spec.Labels[labelReplicas] != "3" {
		t.Fatal("le second arrêt a changé le service")
	}
	if _, err := scale(s, 3); err != nil || s.Spec.Labels[labelReplicas] != "" {
		t.Fatal("l'étiquette devrait disparaître au démarrage")
	}
}

func TestScaleRefuse(t *testing.T) {
	for _, n := range []int{-1, maxReplicas + 1} {
		if _, err := scale(replicated(1), n); err == nil {
			t.Errorf("%d répliques acceptées", n)
		}
	}
	global := &swarm.Service{Spec: swarm.ServiceSpec{Mode: swarm.ServiceMode{Global: &swarm.GlobalService{}}}}
	if _, err := scale(global, 2); err == nil {
		t.Error("un service global n'a pas de répliques")
	}
}

func TestNexoraSeProtege(t *testing.T) {
	if !isOwn("nexora_agent", nil) || !isOwn("x", map[string]string{labelStack: ownStack}) {
		t.Error("un service de Nexora n'est pas protégé")
	}
	if isOwn("nexorable", nil) || isOwn("web", map[string]string{labelStack: "site"}) {
		t.Error("un service de l'utilisateur est bloqué")
	}
}

func TestComposeRefuseLesActionsSwarm(t *testing.T) {
	r := &Reader{}
	if err := r.runCompose(context.Background(), []container.Summary{{ID: "a"}}, core.ServiceOrder{Action: core.ActionRemove}); err == nil {
		t.Error("la suppression d'un service Compose doit être refusée")
	}
}
