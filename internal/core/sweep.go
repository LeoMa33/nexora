package core

import (
	"context"
	"time"
)

// SweepOrder demande de rendre la place que tient un registre privé pour des
// images déjà supprimées.
type SweepOrder struct {
	// Apply est faux pour un aperçu : le registre continue alors de tourner.
	Apply bool `json:"apply"`
	// Untagged retire aussi les versions que plus aucune étiquette ne désigne.
	Untagged bool `json:"untagged"`
	// Names retire aussi les noms d'image qui ne mènent plus à rien.
	Names bool `json:"names"`
	// Keep liste des empreintes à ne jamais retirer.
	Keep []string `json:"keep"`
}

// Sweep est le résultat d'un nettoyage, ou ce qu'il ferait.
type Sweep struct {
	Version string `json:"version"` // du registre
	Blobs   int    `json:"blobs"`   // morceaux d'image sans usage
	Bytes   int64  `json:"bytes"`   // place qu'ils tiennent
	Total   int64  `json:"total"`   // place de toutes les images
	// Images liste les versions sans étiquette retirées, « chemin@empreinte ».
	Images []string `json:"images"`
	// Kept liste celles dont un service a encore besoin : elles bloquent le retrait.
	Kept []string `json:"kept"`
	// Empty liste les noms d'image qui n'ont, ou n'auront, plus aucune version.
	Empty []string `json:"empty"`
	// More est la place en plus si les versions sans étiquette partaient aussi.
	More int64 `json:"more"`
	// Untagged est vrai si ce registre sait retirer ces versions sans abîmer
	// les images prévues pour plusieurs types de processeur.
	Untagged bool `json:"untagged"`
}

// SweepWait borne un nettoyage, pendant lequel le registre est arrêté.
const SweepWait = 10 * time.Minute

// Sweeper nettoie un registre qui tourne comme service sur ce serveur.
type Sweeper interface {
	SweepRegistry(ctx context.Context, id string, o SweepOrder) (Sweep, error)
}
