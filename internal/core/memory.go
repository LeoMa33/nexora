package core

import (
	"context"
	"time"
)

// Lost est un réglage fait dans Nexora que le service n'a plus, le plus
// souvent parce que sa stack a été redéployée depuis un ancien fichier.
type Lost struct {
	Key  string `json:"key"`
	Kind string `json:"kind" enum:"image,command,env,mount,network,secret,config,port,replicas,limits,fine"`
	Name string `json:"name"`
	// Value est le réglage de Nexora, Now celui en place. Vides si Hidden.
	Value  string `json:"value"`
	Now    string `json:"now"`
	Hidden bool   `json:"hidden"`
	// Drop est vrai si Nexora avait retiré ce réglage.
	Drop bool `json:"drop"`
	// Conflict est vrai si le service a reçu entre-temps une troisième valeur.
	Conflict bool `json:"conflict"`
}

// Absent est un service disparu que Nexora sait recréer.
type Absent struct {
	Name  string    `json:"name"`
	Stack string    `json:"stack"`
	Image string    `json:"image"`
	At    time.Time `json:"at"`
}

// RestoreOrder remet les réglages choisis. Nexora oublie les autres.
type RestoreOrder struct {
	Keys    []string `json:"keys" maxItems:"500"`
	Overlap bool     `json:"overlap,omitempty"`
}

// StackFile est la description à jour d'une stack, au format Compose.
type StackFile struct {
	Path string `json:"path"`
	// Text masque les valeurs sensibles. Le fichier du serveur les contient.
	Text   string `json:"text"`
	Masked bool   `json:"masked"`
}

// Keeper retient les changements faits dans Nexora.
type Keeper interface {
	Restore(ctx context.Context, id string, order RestoreOrder) error
	// Recreate remet un service disparu avec ses derniers réglages.
	Recreate(ctx context.Context, name string, auth *RegistryAuth) (Created, error)
	Forget(ctx context.Context, name string) error
	StackFile(ctx context.Context, stack string) (StackFile, error)
}
