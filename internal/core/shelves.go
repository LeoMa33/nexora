package core

import (
	"context"
	"time"
)

// ShelfQuery interroge un registre avec ses identifiants. Known liste les
// images déjà utilisées, pour les registres qui ne donnent pas leur liste.
type ShelfQuery struct {
	Action string       `json:"action"` // look, versions ou delete
	Auth   RegistryAuth `json:"auth"`
	Repo   string       `json:"repo,omitempty"` // chemin sans le registre
	Known  []string     `json:"known,omitempty"`
	// IDs sont les versions à supprimer. Keep liste les versions et les
	// empreintes dont un service a besoin.
	IDs  []string `json:"ids,omitempty"`
	Keep []string `json:"keep,omitempty"`
}

// RegistryShelf est ce qu'un registre montre à ce compte.
type RegistryShelf struct {
	Repos  []ShelfRepo `json:"repos"`
	Rights []string    `json:"rights"`
	Notes  []string    `json:"notes"`
}

type ShelfRepo struct {
	Path     string    `json:"path"`
	Private  bool      `json:"private"`
	Updated  time.Time `json:"updated"`
	Versions int       `json:"versions"` // 0 si le registre ne le dit pas
	Services []string  `json:"services"`
	// Empty est vrai si plus aucune étiquette ne mène à cette image.
	Empty bool `json:"empty"`
}

// ShelfVersion est une image publiée, avec toutes ses étiquettes et toutes ses
// architectures.
type ShelfVersion struct {
	ID        string    `json:"id"`
	Tags      []string  `json:"tags"`
	Digest    string    `json:"digest"`
	Created   time.Time `json:"created"`
	Size      int64     `json:"size"`
	Platforms []string  `json:"platforms"`
	// Parts sont les empreintes que cette image regroupe.
	Parts []string `json:"parts"`
	// Services s'en servent. Former l'ont utilisée et peuvent y revenir.
	Services []string `json:"services"`
	Former   []string `json:"former"`
}

type ShelfPage struct {
	Versions  []ShelfVersion `json:"versions"`
	CanDelete bool           `json:"canDelete"`
	// Partial est vrai si le registre en a d'autres.
	Partial bool   `json:"partial"`
	Note    string `json:"note"`
	Link    string `json:"link"` // page du registre où supprimer à la main
}

type ShelfAnswer struct {
	Shelf   RegistryShelf `json:"shelf"`
	Page    ShelfPage     `json:"page"`
	Cleaned Cleaned       `json:"cleaned"`
	Refused string        `json:"refused,omitempty"`
}

// ShelfWait laisse le temps de lire quelques centaines de versions.
const ShelfWait = 100 * time.Second

// ShelfKeeper interroge les registres, depuis un conteneur à part.
type ShelfKeeper interface {
	AskShelf(ctx context.Context, q ShelfQuery) (ShelfAnswer, error)
}
