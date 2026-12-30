package core

import (
	"context"
	"time"
)

// EachPush suit une image publiée sous une étiquette différente à chaque envoi.
const EachPush = "sha-*"

// GitQuery demande où en sont une branche et l'image qu'elle produit.
type GitQuery struct {
	Address string `json:"address"`
	Branch  string `json:"branch"`
	Token   string `json:"token,omitempty"`
	// Known est le dernier envoi déjà lu : son titre n'est pas redemandé.
	Known string `json:"known,omitempty"`
	// Image est le nom de l'image, sans étiquette, et Follow l'étiquette suivie.
	Image  string        `json:"image"`
	Follow string        `json:"follow"`
	Auth   *RegistryAuth `json:"auth,omitempty"`
	// Seen sont les empreintes dont l'origine est déjà connue.
	Seen []string `json:"seen,omitempty"`
}

type Commit struct {
	Sha    string    `json:"sha"`
	Title  string    `json:"title"`
	Author string    `json:"author"`
	At     time.Time `json:"at"`
}

type GitAnswer struct {
	Commit Commit `json:"commit"`
	// Refused est une explication pour l'utilisateur.
	Refused string `json:"refused,omitempty"`
	// Image est l'image trouvée, vide si elle n'est pas encore publiée.
	Image    string `json:"image"`
	Digest   string `json:"digest"`
	Revision string `json:"revision"` // envoi dont l'image dit venir
}

// GitReader lit des dépôts et des registres.
type GitReader interface {
	AskGit(ctx context.Context, q []GitQuery) ([]GitAnswer, error)
}
