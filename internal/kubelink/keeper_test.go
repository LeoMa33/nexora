package kubelink

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	ca := base64.StdEncoding.EncodeToString([]byte("autorité"))
	good := `
current-context: b
contexts:
- {name: a, context: {cluster: ca, user: ua}}
- {name: b, context: {cluster: cb, user: ub}}
clusters:
- {name: ca, cluster: {server: "https://192.0.2.1:6443"}}
- {name: cb, cluster: {server: "https://k8s.exemple.cloud", certificate-authority-data: ` + ca + `}}
users:
- {name: ua, user: {token: faux}}
- {name: ub, user: {token: bon}}
`
	a, err := Parse(good)
	if err != nil || a.Address != "k8s.exemple.cloud:443" || a.Token != "bon" || string(a.CA) != "autorité" {
		t.Fatalf("contexte actif mal lu : %+v %v", a, err)
	}
	for name, text := range map[string]string{
		"pas un kubeconfig":      "bonjour",
		"certificat non vérifié": strings.Replace(good, "certificate-authority-data: "+ca, "insecure-skip-tls-verify: true", 1),
		"certificat sur le PC":   strings.Replace(good, "certificate-authority-data: "+ca, "certificate-authority: /home/moi/ca.crt", 1),
		"adresse sans TLS":       strings.Replace(good, "https://k8s", "http://k8s", 1),
		"sans accès":             strings.Replace(good, "{token: bon}", "{exec: {command: aws}}", 1),
	} {
		if _, err := Parse(text); err == nil {
			t.Errorf("%s : accepté", name)
		}
	}
}
