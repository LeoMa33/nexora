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

// ClusterReader lit un orchestrateur. Aucune méthode ne modifie quoi que ce
// soit : les opérations d'écriture auront leur propre interface.
type ClusterReader interface {
	Cluster(ctx context.Context) (Cluster, error)
	Report(ctx context.Context) (NodeReport, error)
	Logs(ctx context.Context, serviceID string, opts LogOptions, emit func(LogLine) error) error
	// Watch appelle changed à chaque évolution, jusqu'à la fin du contexte.
	Watch(ctx context.Context, changed func()) error
}
