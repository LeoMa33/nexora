// Package fleet réunit les orchestrateurs d'un serveur derrière un seul agent.
// Une demande va à celui qui possède l'objet ; aucune ne passe de l'un à l'autre.
package fleet

import (
	"context"
	"log/slog"
	"maps"

	"github.com/LeoMa33/nexora/internal/adapters/kube"
	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/core"
)

// Fleet répond comme Swarm, sauf pour ce qui vit dans Kubernetes.
type Fleet struct {
	*swarm.Reader
	kube *kube.Reader
}

func New(s *swarm.Reader, k *kube.Reader) *Fleet { return &Fleet{s, k} }

func (f *Fleet) Report(ctx context.Context) (core.NodeReport, error) {
	r, err := f.Reader.Report(ctx)
	if err != nil {
		return r, err
	}
	k, usage := f.kube.Snapshot()
	if k.Gate {
		r.Kube = &k
		maps.Copy(r.Services, usage)
	}
	return r, nil
}

func (f *Fleet) Watch(ctx context.Context, changed func()) error {
	f.kube.OnChange(changed)
	return f.Reader.Watch(ctx, changed)
}

func (f *Fleet) Logs(ctx context.Context, id string, o core.LogOptions, emit func(core.LogLine) error) error {
	if f.kube.Has(id) {
		return f.kube.Logs(ctx, id, o, emit)
	}
	return f.Reader.Logs(ctx, id, o, emit)
}

func (f *Fleet) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	if f.kube.Has(id) {
		return f.kube.RunService(ctx, id, o)
	}
	return f.Reader.RunService(ctx, id, o)
}

func (f *Fleet) LinkKube(ctx context.Context, a core.KubeAccess) error {
	return f.kube.LinkKube(ctx, a)
}
func (f *Fleet) AddDoor(ctx context.Context, o core.DoorOrder) (core.KubeDoor, error) {
	return f.kube.AddDoor(ctx, o)
}
func (f *Fleet) AddPassage(ctx context.Context, p core.PassageSpec) error {
	return f.kube.AddPassage(ctx, p)
}
func (f *Fleet) DropPassage(ctx context.Context, id string) error { return f.kube.DropPassage(ctx, id) }
func (f *Fleet) UnlinkKube(ctx context.Context) error             { return f.kube.UnlinkKube(ctx) }

// TurnKube retire la liaison avant de retirer le cluster : il ne sera pas pris
// pour une panne.
func (f *Fleet) TurnKube(ctx context.Context, a core.KubeAction) (core.KubeAccess, error) {
	if a == core.KubeRemove {
		if err := f.kube.UnlinkKube(ctx); err != nil {
			slog.Warn("délier Kubernetes", "erreur", err)
		}
	}
	return f.Reader.TurnKube(ctx, a)
}
