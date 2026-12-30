package core

import (
	"context"
	"errors"
)

// ErrNotManager est renvoyé par un serveur qui ne dirige pas le cluster.
var ErrNotManager = errors.New("ce serveur n'est pas un manager")

// ErrNotFound est renvoyé quand la ressource demandée n'existe pas.
var ErrNotFound = errors.New("ressource introuvable")

type LogOptions struct {
	Tail   int
	Follow bool
}

// Refusal est un refus dont le message peut être montré tel quel.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// SecretWriter remplace la valeur d'un secret. Il ne sait pas la relire.
type SecretWriter interface {
	// ReplaceSecret enregistre une nouvelle valeur, puis relance les services
	// donnés pour qu'ils la lisent. Les autres gardent l'ancienne.
	ReplaceSecret(ctx context.Context, id, key string, value []byte, services []string) (SecretChange, error)
	// ApplySecret relance les services donnés avec la dernière valeur.
	ApplySecret(ctx context.Context, id string, services []string) (SecretChange, error)
}

// Operator modifie les services et les réseaux.
type Operator interface {
	ChangeNetwork(ctx context.Context, order NetworkOrder) (NetworkChange, error)
	// Attachment vérifie qu'un service est bien dans un réseau, ou qu'il l'a
	// quitté si in est faux.
	Attachment(ctx context.Context, network, service string, in bool) (Attachment, error)
	DeleteNetwork(ctx context.Context, id string) error
	RunService(ctx context.Context, id string, order ServiceOrder) error
	// CreateVolume crée un volume vide.
	CreateVolume(ctx context.Context, order VolumeOrder) error
	// DropVolume supprime un volume que plus aucun conteneur n'utilise.
	DropVolume(ctx context.Context, name string) error
}

// Builder crée et modifie des services.
type Builder interface {
	Draft(ctx context.Context, id string) (Draft, error)
	CreateService(ctx context.Context, order DraftOrder) (Created, error)
	UpdateService(ctx context.Context, id string, order DraftOrder) error
	// PreviewFile montre ce qui changera dans le fichier d'un service Compose.
	PreviewFile(ctx context.Context, id string, draft Draft) (FilePreview, error)
	CreateSecret(ctx context.Context, order SealedOrder) (Created, error)
	// ImageVersions interroge le registre de l'image.
	ImageVersions(ctx context.Context, q ImageQuery) (Versions, error)
}

// ClusterReader lit un orchestrateur. Aucune méthode ne modifie quoi que ce
// soit : chaque famille d'écritures a sa propre interface.
type ClusterReader interface {
	Cluster(ctx context.Context) (Cluster, error)
	Report(ctx context.Context) (NodeReport, error)
	Logs(ctx context.Context, serviceID string, opts LogOptions, emit func(LogLine) error) error
	// Watch appelle changed à chaque évolution, jusqu'à la fin du contexte.
	Watch(ctx context.Context, changed func()) error
}
