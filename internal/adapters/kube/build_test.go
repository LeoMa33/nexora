package kube

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/LeoMa33/nexora/internal/core"
)

func essai() *session {
	return &session{api: fake.NewClientset(), kick: make(chan struct{}, 1)}
}

func brouillon() core.Draft {
	return core.Draft{
		Orchestrator: core.KindKubernetes, Name: "site", Stack: "vitrine", Mode: "replicated", Replicas: 2, Image: "nginx:1.28",
		Env:     []core.EnvVar{{Name: "MODE", Value: "prod"}, {Name: "CLE", From: "secret:acces/jeton"}},
		Ports:   []core.DraftPort{{Target: 80, Published: 8080, Protocol: "tcp", Mode: "cluster"}},
		Mounts:  []core.Mount{{Type: "volume", Source: "pages", Target: "/data"}, {Type: "bind", Source: "/srv/x", Target: "/x", ReadOnly: true}},
		Secrets: []core.DraftFile{{Name: "acces", Path: "/run/secrets/jeton", Value: "abc"}},
		Configs: []core.DraftFile{{Name: "reglages", Path: "/etc/app.conf", Value: "a=1"}},
		Limits:  core.Limits{MemoryBytes: 128 << 20, CPUs: .5}, StartFirst: true,
	}
}

func TestBuild(t *testing.T) {
	ctx, s, made := context.Background(), essai(), undo{}
	d := brouillon()
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.build(ctx, d, &core.RegistryAuth{Host: "ghcr.io", Username: "u", Password: "p"}, nil, &made); err != nil {
		t.Fatal(err)
	}
	x, err := s.api.AppsV1().Deployments("vitrine").Get(ctx, "site", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if c := x.Spec.Template.Spec.Containers[0]; c.ReadinessProbe == nil || len(c.VolumeMounts) != 4 || c.VolumeMounts[2].SubPath != "jeton" {
		t.Errorf("conteneur : %+v", c)
	}
	if p := x.Spec.Template.Spec.ImagePullSecrets; len(p) != 1 || p[0].Name != "nexora-registre-ghcr-io" {
		t.Errorf("accès au registre : %v", p)
	}

	// Relire puis enregistrer sans rien changer ne doit rien changer.
	l := load{kind: "Deployment", ns: "vitrine", name: "site", mode: "replicated", template: x.Spec.Template}
	front, err := s.front(ctx, l)
	if err != nil || front == nil {
		t.Fatal(front, err)
	}
	a, err := s.open(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	back := draftOf(l, a, front)
	if back.Ports[0] != d.Ports[0] || len(back.Mounts) != 2 || back.Secrets[0].Key != "jeton" || !back.StartFirst || back.Limits != d.Limits {
		t.Errorf("relu : %+v", back)
	}
	if e := back.Env[1]; !e.Hidden || e.From != "secret:acces/jeton" {
		t.Errorf("variable : %+v", e)
	}
	before := a.template.DeepCopy()
	if err := s.fill(ctx, "vitrine", a.template, back, nil, &made); err != nil {
		t.Fatal(err)
	}
	if before.String() != a.template.String() {
		t.Errorf("enregistrer sans changement modifie le pod :\n%s\n%s", before, a.template)
	}

	// Un volume retiré quitte le pod, et reste dans le cluster.
	back.Mounts = back.Mounts[1:]
	if err := s.fill(ctx, "vitrine", a.template, back, nil, &made); err != nil {
		t.Fatal(err)
	}
	for _, v := range a.template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			t.Error("volume resté dans le pod")
		}
	}

	// Rendre un port public garde l'adresse interne.
	front.Spec.ClusterIP = "10.43.0.7"
	back.Ports[0].Mode = "balancer"
	if err := s.reopen(ctx, l, front, back.Ports, nil, &undo{}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.api.CoreV1().Services("vitrine").Get(ctx, "site", metav1.GetOptions{})
	if got.Spec.Type != corev1.ServiceTypeLoadBalancer || got.Spec.ClusterIP != "10.43.0.7" || got.Spec.Ports[0].Port != 8080 {
		t.Errorf("adresse : %+v", got.Spec)
	}

	// Ce qu'un refus avait créé repart.
	made.run(ctx)
	if list, _ := s.api.CoreV1().Secrets("vitrine").List(ctx, metav1.ListOptions{}); len(list.Items) != 1 { // l'accès au registre reste
		t.Errorf("secrets restants : %d", len(list.Items))
	}
	if list, _ := s.api.AppsV1().Deployments("vitrine").List(ctx, metav1.ListOptions{}); len(list.Items) != 0 {
		t.Error("déploiement resté")
	}
}

func TestStatefulKeepsVolumes(t *testing.T) {
	l := load{kind: "StatefulSet", name: "base", template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "base", VolumeMounts: []corev1.VolumeMount{{Name: "donnees", MountPath: "/data"}}}}}}}
	d := core.Draft{Orchestrator: core.KindKubernetes, Name: "base", Image: "postgres:18", Mode: stateful, Mounts: []core.Mount{{Type: "volume", Source: "donnees", Target: "/data"}}}
	if err := checkUpdate(d, l); err != nil {
		t.Error(err)
	}
	d.Mounts = nil
	if err := checkUpdate(d, l); err == nil {
		t.Error("retrait accepté")
	}
}

func TestStrategy(t *testing.T) {
	if strategy(false).Type != appsv1.RecreateDeploymentStrategyType || strategy(true).RollingUpdate.MaxUnavailable.IntValue() != 0 {
		t.Error("mise à jour")
	}
}

func TestKeysOf(t *testing.T) {
	f := &metav1.FieldsV1{}
	f.SetRawBytes([]byte(`{"f:data":{".":{},"f:jeton":{},"f:cle":{}},"f:type":{}}`))
	if got := keysOf([]metav1.ManagedFieldsEntry{{FieldsV1: f}}); strings.Join(got, ",") != "cle,jeton" {
		t.Error(got)
	}
}
