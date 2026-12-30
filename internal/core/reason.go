package core

import (
	"cmp"
	"regexp"
	"strings"
)

var exit = regexp.MustCompile(`(?:non-zero exit|exited with code|exit code)\D*(\d+)`)

// Explain dit en clair pourquoi un conteneur s'est arrêté.
func Explain(reason string) string {
	m := exit.FindStringSubmatch(reason)
	if m == nil {
		return cmp.Or(strings.TrimSpace(reason), "Son conteneur s'est arrêté sans donner de raison")
	}
	if strings.Contains(reason, "unhealthy") {
		return "Arrêté parce que son contrôle de santé échouait"
	}
	switch m[1] {
	case "137":
		return "Arrêté de force (code 137), souvent faute de mémoire"
	case "139":
		return "Son programme a planté (code 139)"
	case "143":
		return "Arrêté à la demande du système (code 143)"
	case "126", "127":
		return "Sa commande de démarrage est introuvable ou interdite (code " + m[1] + ")"
	}
	return "Son programme s'est arrêté en erreur (code " + m[1] + ")"
}
