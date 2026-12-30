package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHelmSaid(t *testing.T) {
	logs := "+ helm upgrade\nError: UPGRADE FAILED: interdit\n+ exit 1\n"
	if got := helmSaid(logs); got != "UPGRADE FAILED: interdit" {
		t.Error(got)
	}
	if helmSaid("rien\n") != "" {
		t.Error("sans erreur, rien à dire")
	}
}

func TestEntryOf(t *testing.T) {
	prefix, front := netv1.PathTypePrefix, "traefik"
	path := func(port netv1.ServiceBackendPort) netv1.HTTPIngressPath {
		return netv1.HTTPIngressPath{Path: "/", PathType: &prefix, Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: "web", Port: port}}}
	}
	x := netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "s"}, Spec: netv1.IngressSpec{IngressClassName: &front,
		Rules: []netv1.IngressRule{{Host: "a.exemple.com", IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{path(netv1.ServiceBackendPort{Number: 80})}}}}}}}
	if e := entryOf(x); e.Custom || e.Host != "a.exemple.com" || e.Paths[0].Port != 80 || e.Front != front {
		t.Errorf("%+v", e)
	}
	all := &netv1.IngressList{Items: []netv1.Ingress{x}}
	web := corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "s"}}
	if got := spotsOf("id", web, all, true); len(got) != 1 || !got[0].Open {
		t.Error(got)
	}
	x.Spec.Rules[0].HTTP.Paths[0] = path(netv1.ServiceBackendPort{Name: "http"})
	if !entryOf(x).Custom {
		t.Error("un port désigné par son nom ne se règle pas ici")
	}
}
