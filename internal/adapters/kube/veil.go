package kube

import (
	"encoding/json"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/LeoMa33/nexora/internal/core"
)

// veil remplace une valeur sensible dans une définition. Laissé tel quel, il
// veut dire « ne change pas cette valeur ».
const veil = "masqué par Nexora"

type object = map[string]any

// hide rend une copie sans les valeurs sensibles, et ces valeurs par emplacement.
func hide(o object) (object, map[string]string) {
	h := hider{}
	kind, _ := o["kind"].(string)
	out := object{}
	for k, v := range o {
		if kind == "Secret" && (k == "data" || k == "stringData") {
			out[k] = h.all(k, v)
			continue
		}
		out[k] = h.walk(k, v)
	}
	if spec, ok := out["spec"].(object); ok && kind == "HelmChart" {
		if text, ok := spec["valuesContent"].(string); ok {
			spec["valuesContent"] = h.text("spec.valuesContent", text)
		}
		if set, ok := spec["set"].(object); ok {
			for k, v := range set {
				set[k] = h.named("spec.set."+k, k, v)
			}
		}
	}
	return out, h
}

type hider map[string]string

func (h hider) mark(at string, v any) string { h[at] = fmt.Sprint(v); return veil }

func (h hider) all(at string, v any) any {
	m, ok := v.(object)
	if !ok {
		return v
	}
	out := object{}
	for k, v := range m {
		out[k] = h.mark(at+"."+k, v)
	}
	return out
}

// walk ne juge que les couples nom et valeur, et les champs « data » : le nom
// d'un champ de Kubernetes (« secretName ») n'annonce pas un secret.
func (h hider) walk(at string, v any) any {
	switch x := v.(type) {
	case object:
		name, named := x["name"].(string)
		out := object{}
		for k, v := range x {
			here := at + "." + k
			text, isText := v.(string)
			if named && isText && k == "value" {
				here = at + "." + name
				if core.IsSensitive(name, text) {
					v = h.mark(here, v)
				}
				out[k] = v
				continue
			}
			out[k] = h.walk(here, v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = h.walk(fmt.Sprintf("%s[%d]", at, i), v)
		}
		return out
	case string:
		// Une adresse avec son mot de passe se cache où qu'elle soit.
		if core.IsSensitive("", x) && strings.Contains(x, "://") {
			return h.mark(at, x)
		}
	}
	if strings.HasPrefix(at, "data.") {
		return h.named(at, strings.TrimPrefix(at, "data."), v)
	}
	return v
}

func (h hider) named(at, name string, v any) any {
	if v == nil {
		return v
	}
	if _, yes := v.(bool); yes {
		return v
	}
	if core.IsSensitive(name, fmt.Sprint(v)) {
		return h.mark(at, v)
	}
	return v
}

// text masque les réglages d'une application Helm, où chaque clé est un nom.
// Sans rien à masquer, le texte garde ses commentaires.
func (h hider) text(at, text string) string {
	var values any
	if err := yaml.Unmarshal([]byte(text), &values); err != nil {
		return h.mark(at, text)
	}
	before := len(h)
	values = h.deep(at, "", values)
	if len(h) == before {
		return text
	}
	out, err := yaml.Marshal(values)
	if err != nil {
		return h.mark(at, text)
	}
	return string(out)
}

func (h hider) deep(at, name string, v any) any {
	switch x := v.(type) {
	case object:
		out := object{}
		pair, named := x["name"].(string)
		for k, v := range x {
			if named && k == "value" {
				out[k] = h.deep(at+"."+pair, pair, v)
				continue
			}
			out[k] = h.deep(at+"."+k, k, v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = h.deep(fmt.Sprintf("%s[%d]", at, i), name, v)
		}
		return out
	}
	return h.named(at, name, v)
}

// unveil remet les valeurs masquées depuis l'objet en place.
func unveil(o, was object) (object, error) {
	kind, _ := o["kind"].(string)
	if spec, ok := o["spec"].(object); ok && kind == "HelmChart" {
		if text, _ := spec["valuesContent"].(string); strings.Contains(text, veil) {
			old, _ := was["spec"].(object)
			had, _ := old["valuesContent"].(string)
			full, err := unveilText(text, had)
			if err != nil {
				return nil, err
			}
			spec["valuesContent"] = full
		}
	}
	out, err := restore(kind, o, was)
	if err != nil {
		return nil, err
	}
	return out.(object), nil
}

func unveilText(text, was string) (string, error) {
	if !strings.Contains(text, veil) {
		return text, nil
	}
	if strings.TrimSpace(text) == veil {
		return was, nil
	}
	var now, old any
	if err := yaml.Unmarshal([]byte(text), &now); err != nil {
		return "", core.Refusal("Les réglages ne sont pas du YAML lisible : " + err.Error())
	}
	if err := yaml.Unmarshal([]byte(was), &old); err != nil {
		old = nil
	}
	full, err := restore("réglages", now, old)
	if err != nil {
		return "", err
	}
	out, err := yaml.Marshal(full)
	return string(out), err
}

func restore(at string, v, was any) (any, error) {
	switch x := v.(type) {
	case string:
		if x != veil {
			return v, nil
		}
		if was == nil {
			return nil, core.Refusal("« " + at + " » porte la mention « " + veil + " », et aucune valeur d'avant ne lui correspond. Écrivez la valeur.")
		}
		return was, nil
	case object:
		old, _ := was.(object)
		for k, v := range x {
			next, err := restore(at+"."+k, v, old[k])
			if err != nil {
				return nil, err
			}
			x[k] = next
		}
	case []any:
		old, _ := was.([]any)
		for i, v := range x {
			next, err := restore(fmt.Sprintf("%s[%d]", at, i), v, twin(v, i, old))
			if err != nil {
				return nil, err
			}
			x[i] = next
		}
	}
	return v, nil
}

// twin retrouve l'élément d'avant par son nom, sinon par sa place : une
// variable déplacée ne doit pas recevoir le secret d'une autre.
func twin(v any, i int, old []any) any {
	if m, ok := v.(object); ok {
		if name, ok := m["name"].(string); ok {
			for _, o := range old {
				if x, ok := o.(object); ok && x["name"] == name {
					return o
				}
			}
			return nil
		}
	}
	if i < len(old) {
		return old[i]
	}
	return nil
}

// turned dit si une valeur masquée a changé d'un objet à l'autre.
func turned(before, after map[string]string) bool {
	for at, v := range after {
		if old, ok := before[at]; ok && old != v {
			return true
		}
	}
	return false
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
