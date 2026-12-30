package kube

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func objectOf(t *testing.T, text string) object {
	t.Helper()
	var o object
	if err := yaml.Unmarshal([]byte(text), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func podAt(o object) object {
	return o["spec"].(object)["template"].(object)["spec"].(object)
}

const veiled = `kind: Deployment
spec:
  template:
    spec:
      volumes: [{name: x, secret: {secretName: jetons}}]
      containers:
      - name: a
        env:
        - {name: MODE, value: calme}
        - {name: DB_PASSWORD, value: cerise}
        - {name: BASE, value: "postgres://u:framboise@base/x"}
        - {name: API_TOKEN, value: mangue}
`

func TestHideAndUnveil(t *testing.T) {
	was := objectOf(t, veiled)
	shown, at := hide(was)
	text := yamlOf(shown)
	for _, w := range []string{"cerise", "framboise", "mangue"} {
		if strings.Contains(text, w) {
			t.Errorf("%s est lisible", w)
		}
	}
	if len(at) != 3 || !strings.Contains(text, "secretName: jetons") || !strings.Contains(text, "calme") {
		t.Fatalf("%v\n%s", at, text)
	}
	// Une variable retirée du milieu ne décale pas les secrets des autres.
	edited := objectOf(t, text)
	pod := podAt(edited)
	env := pod["containers"].([]any)[0].(object)
	env["env"] = append(env["env"].([]any)[:1:1], env["env"].([]any)[2:]...)
	full, err := unveil(edited, was)
	if err != nil {
		t.Fatal(err)
	}
	got := yamlOf(full)
	if !strings.Contains(got, "mangue") || strings.Contains(got, "cerise") || strings.Contains(got, veil) {
		t.Fatal(got)
	}
	if _, err := unveil(objectOf(t, text), object{}); err == nil {
		t.Error("une valeur masquée sans original doit être refusée")
	}
	_, after := hide(objectOf(t, strings.Replace(veiled, "cerise", "poire", 1)))
	if !turned(at, after) || turned(at, at) {
		t.Error("le changement d'une valeur masquée doit se voir")
	}
}

func TestHideSecretsAndCharts(t *testing.T) {
	shown, _ := hide(objectOf(t, "kind: Secret\ndata: {tout: Y2VyaXNl}\nstringData: {mode: calme}\n"))
	if text := yamlOf(shown); strings.Contains(text, "Y2VyaXNl") || strings.Contains(text, "calme") {
		t.Error(text)
	}
	was := objectOf(t, "kind: HelmChart\nspec:\n  valuesContent: |\n    # note\n    auth:\n      rootPassword: cerise\n      username: jean\n")
	shown, _ = hide(was)
	text := yamlOf(shown)
	if strings.Contains(text, "cerise") {
		t.Fatal(text)
	}
	full, err := unveil(objectOf(t, text), was)
	if err != nil || !strings.Contains(yamlOf(full), "rootPassword: cerise") {
		t.Error(err, yamlOf(full))
	}
	plain := "# note\ntaille: 2\n"
	if got := (hider{}).text("x", plain); got != plain {
		t.Error("sans secret, les commentaires restent :", got)
	}
}

func TestParseAndRisks(t *testing.T) {
	docs, err := parse("---\napiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Pod, metadata: {name: a}, spec: {hostNetwork: true, containers: [{name: c, securityContext: {privileged: true}}], volumes: [{name: r, hostPath: {path: /}}]}}\n---\n# vide\n---\napiVersion: batch/v1\nkind: CronJob\nmetadata: {name: b}\nspec: {jobTemplate: {spec: {template: {spec: {containers: [{name: c, ports: [{hostPort: 80}]}]}}}}}\n")
	if err != nil || len(docs) != 2 {
		t.Fatal(len(docs), err)
	}
	if got := risks(docs[0].Object); len(got) != 3 {
		t.Error(got)
	}
	if got := risks(docs[1].Object); len(got) != 1 {
		t.Error(got)
	}
	for _, bad := range []string{"", "a: [", "kind: Pod\nkind: Pod", "kind: Pod\napiVersion: v1"} {
		if _, err := parse(bad); err == nil {
			t.Errorf("%q devrait être refusé", bad)
		}
	}
}
