package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

func guarded(name string, notes map[string]string) load {
	l := load{kind: "Deployment", ns: "club", name: name, uid: "u", selector: "app=" + name}
	l.meta.Annotations = notes
	l.template.Labels = map[string]string{"app": name}
	return l
}

func TestPolicies(t *testing.T) {
	out := &result{loads: map[string]load{
		"api": guarded("api", map[string]string{
			markInternet: `{"cut":true,"allow":[{"host":"api.exemple.com","port":443},{"host":"muet.exemple.com","port":0}]}`,
			markCallers:  `{"only":true,"list":[{"service":"club/web","ports":[8080]},{"service":"","ports":[]},{"service":"club/parti","ports":[]}]}`,
		}),
		"web": guarded("web", nil),
		"try": guarded("web"+core.TrialSuffix, map[string]string{markTrial: "web"}),
		"new": guarded("api"+core.TrialSuffix, map[string]string{markTrial: "api"}),
	}}
	out.place(corev1.Node{Spec: corev1.NodeSpec{PodCIDR: "10.42.0.0/24"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Address: "203.0.113.9"}, {Address: "srv"}}}})
	all := out.wanted(map[string][]string{"api.exemple.com": {"203.0.113.4", "2001:db8::4"}})
	if len(all) != 4 {
		t.Fatalf("%d règles : la version à l'essai doit suivre l'originale", len(all))
	}

	in := all["club/nexora-api-appelants"].Spec
	if len(in.Ingress) != 3 {
		// Un appelant disparu ne doit pas laisser une règle vide, qui ouvrirait à tous.
		t.Fatalf("%d entrées", len(in.Ingress))
	}
	if web := in.Ingress[1]; len(web.From) != 2 || len(web.Ports) != 2 || web.Ports[0].Port.IntValue() != 8080 {
		t.Errorf("appelant mal traduit : %+v", web)
	}
	if b := in.Ingress[2].From[0].IPBlock; b.CIDR != "0.0.0.0/0" || len(b.Except) != 1 || b.Except[0] != "10.42.0.0/24" {
		t.Errorf("hors du cluster : %+v", b)
	}

	eg := all["club/nexora-api-internet"].Spec
	if len(eg.Egress) != 2 || len(eg.Egress[1].To) != 1 || eg.Egress[1].To[0].IPBlock.CIDR != "203.0.113.4/32" {
		t.Fatalf("sorties : %+v", eg.Egress)
	}
	host := false
	for _, p := range eg.Egress[0].To {
		host = host || p.IPBlock != nil && p.IPBlock.CIDR == "203.0.113.9/32"
	}
	if !host || eg.PodSelector.MatchLabels["app"] != "api" {
		t.Error("le serveur doit rester joignable")
	}
}

func TestRival(t *testing.T) {
	out := &result{loads: map[string]load{"api": guarded("api", map[string]string{markCallers: `{"only":true}`})}, nets: []string{"10.42.0.0/24"}}
	p := out.wanted(nil)["club/nexora-api-appelants"]
	list := append([]netv1.NetworkPolicy{}, p)
	pod := out.loads["api"].template.Labels
	if why := rival(list, "club", pod, p.Spec.PolicyTypes[0]); why != "" {
		t.Error("la règle de Nexora n'est pas une étrangère")
	}
	p.Labels, p.Spec.PodSelector = nil, metav1.LabelSelector{}
	if rival([]netv1.NetworkPolicy{p}, "club", pod, p.Spec.PolicyTypes[0]) == "" || rival([]netv1.NetworkPolicy{p}, "vitrine", pod, p.Spec.PolicyTypes[0]) != "" {
		t.Error("règle étrangère mal reconnue")
	}
}
