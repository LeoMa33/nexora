package kube

import (
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestFine(t *testing.T) {
	uid := int64(10)
	pod := func(c corev1.Container) *corev1.PodTemplateSpec {
		c.Name = "a"
		return &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{c}, SecurityContext: &corev1.PodSecurityContext{RunAsUser: &uid}}}
	}
	http := func(path string) *corev1.Probe {
		return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromString("web")}}}
	}
	named := []corev1.ContainerPort{{Name: "web", ContainerPort: 8080}}
	for name, c := range map[string]struct {
		in   corev1.Container
		kind string
	}{
		"rien":        {corev1.Container{}, core.ProbeNone},
		"port nommé":  {corev1.Container{Ports: named, ReadinessProbe: http("/"), LivenessProbe: http("/")}, core.ProbeHTTP},
		"différentes": {corev1.Container{Ports: named, ReadinessProbe: http("/"), LivenessProbe: http("/vie")}, core.ProbeKept},
		"grpc":        {corev1.Container{LivenessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{GRPC: &corev1.GRPCAction{Port: 1}}}}, core.ProbeKept},
	} {
		x := pod(c.in)
		before, _ := json.Marshal(x)
		f := fineOf(x)
		if f.Health.Kind != c.kind || f.User != "10" {
			t.Errorf("%s : %+v", name, f)
		}
		fillFine(x, f)
		if after, _ := json.Marshal(x); string(after) != string(before) {
			t.Errorf("%s change sans raison :\n%s\n%s", name, before, after)
		}
		for _, h := range []core.Probe{
			{Kind: core.ProbeHTTP, Path: "/sante", Port: 80, Every: 20, Wait: 3, Tries: 2, Restart: false},
			{Kind: core.ProbeTCP, Port: 80, Every: 20, Wait: 3, Tries: 2, Start: 30, Restart: true},
			{Kind: core.ProbeCommand, Test: []string{"CMD-SHELL", "ls"}, Every: 10, Wait: 3, Tries: 3, Restart: true},
			{Kind: core.ProbeNone},
		} {
			want := core.Fine{Reserved: core.Limits{CPUs: 0.1, MemoryBytes: 1 << 20}, Health: h, User: "1000:2000", ReadOnly: true, NoNewPrivileges: true, DropAll: true, CapAdd: []string{"CHOWN"}, Grace: 60}
			fillFine(x, want)
			if got := fineOf(x); !got.Same(want) {
				t.Errorf("%s : voulu %+v, relu %+v", name, want, got)
			}
		}
		fillFine(x, core.Fine{Health: core.Probe{Kind: core.ProbeNone}})
		if got := fineOf(x); got.User != "" || got.ReadOnly || got.DropAll || got.Reserved != (core.Limits{}) {
			t.Errorf("%s : tout retirer laisse %+v", name, got)
		}
	}
}
