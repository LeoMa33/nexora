package core

import (
	"context"
	"io"
)

// TermSize est la taille d'un terminal, en caractères.
type TermSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// Sound ramène une taille reçue du navigateur à des bornes raisonnables.
func (s TermSize) Sound() TermSize {
	return TermSize{Cols: min(max(s.Cols, 20), 500), Rows: min(max(s.Rows, 5), 300)}
}

// Shell est un terminal ouvert dans un conteneur. Le fermer arrête aussi ce
// qui y tournait.
type Shell interface {
	io.ReadWriteCloser
	Resize(TermSize) error
}

// ShellKeeper ouvre un terminal dans une réplique d'un service.
type ShellKeeper interface {
	OpenShell(ctx context.Context, service, replica string, size TermSize) (Shell, error)
}
