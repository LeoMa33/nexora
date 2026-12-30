package kube

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// risks dit ce qu'une définition ouvre : elle peut venir d'un site inconnu.
func risks(o object) []string {
	out := []string{}
	add := func(text string) {
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	kind, _ := o["kind"].(string)
	m, _ := o["metadata"].(object)
	if ns, _ := m["namespace"].(string); system(ns) {
		add("Cet objet se place parmi ceux du cluster lui-même. Une erreur ici peut arrêter tous vos services Kubernetes.")
	}
	spec, _ := o["spec"].(object)
	switch kind {
	case "ClusterRoleBinding", "RoleBinding":
		role, _ := o["roleRef"].(object)
		if role["name"] == "cluster-admin" {
			add("Donne tous les droits sur le cluster, donc sur le serveur.")
		}
	case "ClusterRole", "Role":
		if raw, _ := json.Marshal(o["rules"]); strings.Contains(string(raw), `"*"`) {
			add("Donne des droits sans limite précise.")
		}
	case "Service":
		switch spec["type"] {
		case "LoadBalancer":
			add("Demande un port public sur le serveur.")
		case "NodePort":
			add("Ouvre un port du serveur à Internet, entre 30000 et 32767.")
		}
	case "PersistentVolume":
		if spec["hostPath"] != nil {
			add("Donne accès à un dossier du serveur.")
		}
	}
	if pod := podIn(o); pod != nil {
		for _, x := range podRisks(*pod) {
			add(x)
		}
	}
	return out
}

// podIn trouve la description d'un pod, où que son type d'objet la range.
func podIn(o object) *corev1.PodSpec {
	at := o["spec"]
	for range 6 {
		m, ok := at.(object)
		if !ok {
			return nil
		}
		if _, ok := m["containers"]; ok {
			raw, _ := json.Marshal(m)
			var p corev1.PodSpec
			if json.Unmarshal(raw, &p) != nil {
				return nil
			}
			return &p
		}
		if t, ok := m["jobTemplate"]; ok {
			at = t
		} else if t, ok := m["template"]; ok {
			at = t
		} else {
			at = m["spec"]
		}
	}
	return nil
}

func podRisks(p corev1.PodSpec) []string {
	out := []string{}
	for _, v := range p.Volumes {
		if v.HostPath != nil {
			out = append(out, "Donne accès au dossier "+v.HostPath.Path+" du serveur.")
		}
	}
	if p.HostNetwork {
		out = append(out, "Utilise le réseau du serveur : ses ports s'ouvrent sans passer par Kubernetes.")
	}
	if p.HostPID || p.HostIPC {
		out = append(out, "Voit les programmes du serveur.")
	}
	for _, c := range append(slices.Clone(p.InitContainers), p.Containers...) {
		for _, x := range c.Ports {
			if x.HostPort > 0 {
				out = append(out, fmt.Sprintf("Ouvre le port %d du serveur.", x.HostPort))
			}
		}
		if s := c.SecurityContext; s != nil {
			if s.Privileged != nil && *s.Privileged {
				out = append(out, "Le conteneur "+c.Name+" a tous les droits sur le serveur.")
			} else if s.Capabilities != nil && len(s.Capabilities.Add) > 0 {
				out = append(out, "Le conteneur "+c.Name+" demande des droits système en plus.")
			}
		}
	}
	return out
}
