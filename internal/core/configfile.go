package core

import (
	"context"
	"time"
)

// ConfigFile est le contenu d'un fichier de configuration et de ses versions.
type ConfigFile struct {
	Name string `json:"name"`
	// Key est l'entrée lue, Keys toutes les entrées d'un fichier de Kubernetes.
	Key     string   `json:"key"`
	Keys    []string `json:"keys"`
	Version int      `json:"version"`
	Content string   `json:"content"`
	// Older liste les versions précédentes, la plus récente d'abord.
	Older []ConfigVersion `json:"older"`
}

// ConfigVersion est une version précédente d'un fichier.
type ConfigVersion struct {
	Version int       `json:"version"`
	At      time.Time `json:"at"`
	Content string    `json:"content"`
}

// ConfigOrder enregistre une version, puis relance les services donnés pour
// qu'ils la lisent. Sans contenu, il relance seulement.
type ConfigOrder struct {
	Key     string  `json:"key,omitempty" maxLength:"253"`
	Content *string `json:"content,omitempty" maxLength:"512000"`
	// Base est la version que l'utilisateur a modifiée.
	Base     int      `json:"base"`
	Services []string `json:"services" maxItems:"200"`
}

// ConfigKeeper lit et modifie les fichiers de configuration.
type ConfigKeeper interface {
	ReadConfig(ctx context.Context, id, key string) (ConfigFile, error)
	WriteConfig(ctx context.Context, id string, o ConfigOrder) (SecretChange, error)
}

// KeptVersions est le nombre de versions précédentes gardées.
const KeptVersions = 10

// ErrMovedOn refuse d'écraser un changement que l'utilisateur n'a pas vu.
const ErrMovedOn = Refusal("Ce fichier a changé depuis que vous l'avez ouvert. Rechargez-le avant de le modifier.")
