package kube

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestTrialCopy(t *testing.T) {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "site", Namespace: "vitrine"}}
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "site"}}
	d.Spec.Template.Labels = map[string]string{"app": "site"}
	d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "site", Image: "nginx:1.27"}}

	got := trialCopy(d, "id", core.TrialOrder{Mode: core.TrialAside, Image: "nginx:1.28"})
	if got.Name != "site"+core.TrialSuffix || got.Spec.Template.Spec.Containers[0].Image != "nginx:1.28" {
		t.Errorf("mauvaise copie : %s %v", got.Name, got.Spec.Template.Spec.Containers)
	}
	// Sinon l'adresse de l'ancienne version enverrait déjà des visiteurs.
	if got.Spec.Template.Labels["app"] != "" || got.Spec.Selector.MatchLabels["app"] != "" {
		t.Errorf("la copie garde les étiquettes de l'original : %v", got.Spec.Template.Labels)
	}
	for k, v := range got.Spec.Selector.MatchLabels {
		if got.Spec.Template.Labels[k] != v {
			t.Errorf("les pods ne correspondent pas au déploiement : %s", k)
		}
	}
	if x := trialOf(got.Annotations); x == nil || x.Of != "id" || x.Mode != core.TrialAside || x.Auto {
		t.Errorf("l'essai ne se relit pas : %+v", x)
	}
	if d.Spec.Template.Spec.Containers[0].Image != "nginx:1.27" {
		t.Error("la copie a changé l'original")
	}
}
