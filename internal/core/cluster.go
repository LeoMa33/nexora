package core

import (
	"context"
	"time"
)

// Swarm décrit les réglages du cluster lui-même.
type Swarm struct {
	Created  time.Time `json:"created"`
	Address  string    `json:"address"` // où un nouveau serveur se présente
	Managers int       `json:"managers"`
	Workers  int       `json:"workers"`
	// Locked est vrai si un manager redémarré attend une clé.
	Locked bool          `json:"locked"`
	Copies []ClusterCopy `json:"copies"`
	// Root est le dossier de Docker sur le serveur.
	Root string `json:"root"`
}

// ClusterCopy est une copie de l'état du cluster, gardée sur le serveur.
type ClusterCopy struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	Size int64     `json:"size"`
}

// NodeOrder règle un serveur du cluster. Un champ vide garde la valeur en place.
type NodeOrder struct {
	Available string `json:"availability,omitempty" enum:"active,pause,drain"`
	Role      string `json:"role,omitempty" enum:"worker,manager"`
}

// ClusterAction change le cluster ou en lit une valeur sensible.
type ClusterAction string

const (
	ClusterJoinWorker    ClusterAction = "join-worker"
	ClusterJoinManager   ClusterAction = "join-manager"
	ClusterRotateWorker  ClusterAction = "rotate-worker"
	ClusterRotateManager ClusterAction = "rotate-manager"
	ClusterLock          ClusterAction = "lock"
	ClusterUnlock        ClusterAction = "unlock"
	ClusterKey           ClusterAction = "key"
	ClusterCopyNow       ClusterAction = "copy"
)

// ClusterAnswer porte la commande ou la clé demandée, si l'action en donne une.
type ClusterAnswer struct {
	Secret string `json:"secret"`
}

type ClusterKeeper interface {
	Swarm(ctx context.Context) (Swarm, error)
	TurnCluster(ctx context.Context, a ClusterAction) (ClusterAnswer, error)
	SetNode(ctx context.Context, id string, o NodeOrder) error
	DropNode(ctx context.Context, id string) error
}

// WasteImage est une image dont rien ne se sert sur ce serveur.
type WasteImage struct {
	ID      string    `json:"id"`
	Tags    []string  `json:"tags"`
	Created time.Time `json:"created"`
	// Size est la place que sa suppression libère à elle seule.
	Size int64 `json:"size"`
	// Local est vrai si aucun registre ne permet de la reprendre.
	Local bool `json:"local"`
}

type WasteContainer struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Image string    `json:"image"`
	Size  int64     `json:"size"`
	Since time.Time `json:"since"`
}

// Waste est ce qui peut être supprimé d'un serveur sans toucher à un service.
type Waste struct {
	Images     []WasteImage     `json:"images"`
	Containers []WasteContainer `json:"containers"`
	Cache      int64            `json:"cache"` // cache de construction
	// Space est la place prise par Docker en tout, utilisée ou non.
	Space DiskSpace `json:"space"`
}

type DiskSpace struct {
	Images  int64 `json:"images"`
	Volumes int64 `json:"volumes"`
	Cache   int64 `json:"cache"`
}

type CleanOrder struct {
	Images     []string `json:"images" maxItems:"2000"`
	Containers []string `json:"containers" maxItems:"2000"`
	Cache      bool     `json:"cache"`
}

type Cleaned struct {
	Freed  int64    `json:"freed"`
	Failed []string `json:"failed"`
}

type Cleaner interface {
	Waste(ctx context.Context) (Waste, error)
	Clean(ctx context.Context, o CleanOrder) (Cleaned, error)
}
