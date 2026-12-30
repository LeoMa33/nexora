package core

import (
	"regexp"
	"strings"
)

var (
	sensitiveName = regexp.MustCompile(`(?i)(pass|pwd|secret|token|key|credential|private|salt|auth|cookie|dsn|webhook|license|cert|connection_?string)`)
	// Une adresse qui contient un mot de passe : schema://utilisateur:motdepasse@hote
	urlCredentials = regexp.MustCompile(`://[^/\s@]*@`)
	// Un jeton glissé dans une adresse ou une suite clé=valeur.
	inlineSecret = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|key|sig|signature)=[^\s&;]+`)
	longRandom   = regexp.MustCompile(`^[A-Za-z0-9+/_=.-]{32,}$`)
	fileSuffix   = regexp.MustCompile(`(?i)_FILE$`)
)

// ParseEnv transforme « NOM=valeur » en variable et retire la valeur dès
// qu'elle peut être un secret. Dans le doute, la valeur est masquée.
func ParseEnv(entry string) EnvVar {
	name, value, _ := strings.Cut(entry, "=")
	if IsSensitive(name, value) {
		return EnvVar{Name: name, Hidden: true}
	}
	return EnvVar{Name: name, Value: value}
}

func IsSensitive(name, value string) bool {
	if value == "" {
		return false
	}
	// MOT_DE_PASSE_FILE=/run/secrets/x donne un chemin, pas un secret.
	if fileSuffix.MatchString(name) && strings.HasPrefix(value, "/") {
		return false
	}
	if sensitiveName.MatchString(name) || urlCredentials.MatchString(value) || inlineSecret.MatchString(value) {
		return true
	}
	return longRandom.MatchString(value) && strings.ContainsAny(value, "0123456789") && !strings.HasPrefix(value, "/")
}
