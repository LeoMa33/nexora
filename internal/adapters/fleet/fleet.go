// Package fleet réunit les orchestrateurs d'un serveur derrière un seul agent.
// Une demande va à celui qui possède l'objet ; aucune ne passe de l'un à l'autre.
package fleet

import (
	"context"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"

	"github.com/LeoMa33/nexora/internal/adapters/kube"
	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/core"
)

// Fleet répond comme Swarm, sauf pour ce qui vit dans Kubernetes.
type Fleet struct {
	*swarm.Reader
	kube  *kube.Reader
	moves mover
	lost  *core.Move // échec dont il ne reste que le message, gardé avec moves
	tell  func()
}

func New(s *swarm.Reader, k *kube.Reader) *Fleet {
	k.Lookup(s.Resolve)
	return &Fleet{Reader: s, kube: k, tell: func() {}}
}

// SetInternet : dans Kubernetes, un nom à suivre demande le programme hôte.
func (f *Fleet) SetInternet(ctx context.Context, o core.InternetOrder) error {
	if !f.kube.Has(o.Service) {
		return f.Reader.SetInternet(ctx, o)
	}
	if o.Cut && len(o.Allow) > 0 {
		if err := f.Reader.NeedResolve(ctx); err != nil {
			return err
		}
	}
	return f.kube.SetInternet(ctx, o)
}

func (f *Fleet) SetCallers(ctx context.Context, o core.CallersOrder) error {
	if f.kube.Has(o.Service) {
		return f.kube.SetCallers(ctx, o)
	}
	return f.Reader.SetCallers(ctx, o)
}

func (f *Fleet) Report(ctx context.Context) (core.NodeReport, error) {
	r, err := f.Reader.Report(ctx)
	if err != nil {
		return r, err
	}
	k, usage := f.kube.Snapshot()
	if k.Gate {
		f.overlay(&k)
		if len(k.Routes) > 0 {
			here := f.Reader.HostNames(ctx)
			k.Routes = slices.Clone(k.Routes)
			for i, x := range k.Routes {
				// Le nom que Docker donne au serveur n'existe pas dans un pod.
				k.Routes[i].OnHost = net.ParseIP(x.Host) != nil && slices.Contains(here, x.Host)
			}
		}
		r.Kube = &k
		maps.Copy(r.Services, usage)
	}
	return r, nil
}

func (f *Fleet) Watch(ctx context.Context, changed func()) error {
	f.kube.OnChange(changed)
	f.moves.mu.Lock()
	f.tell = changed
	f.moves.mu.Unlock()
	f.Reader.OnRaise(changed)
	return f.Reader.Watch(ctx, changed)
}

func (f *Fleet) Logs(ctx context.Context, id string, o core.LogOptions, emit func(core.LogLine) error) error {
	if f.kube.Has(id) {
		return f.kube.Logs(ctx, id, o, emit)
	}
	return f.Reader.Logs(ctx, id, o, emit)
}

func (f *Fleet) OpenShell(ctx context.Context, id, replica string, size core.TermSize) (core.Shell, error) {
	if f.kube.Has(id) {
		return f.kube.OpenShell(ctx, id, replica, size)
	}
	return f.Reader.OpenShell(ctx, id, replica, size)
}

func (f *Fleet) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	if f.kube.Has(id) {
		return f.kube.RunService(ctx, id, o)
	}
	return f.Reader.RunService(ctx, id, o)
}

func (f *Fleet) Draft(ctx context.Context, id string) (core.Draft, error) {
	if f.kube.Has(id) {
		return f.kube.Draft(ctx, id)
	}
	return f.Reader.Draft(ctx, id)
}

func (f *Fleet) CreateService(ctx context.Context, o core.DraftOrder) (core.Created, error) {
	if o.Draft.Orchestrator == core.KindKubernetes {
		return f.kube.CreateService(ctx, o)
	}
	return f.Reader.CreateService(ctx, o)
}

func (f *Fleet) UpdateService(ctx context.Context, id string, o core.DraftOrder) error {
	if f.kube.Has(id) {
		return f.kube.UpdateService(ctx, id, o)
	}
	return f.Reader.UpdateService(ctx, id, o)
}

func (f *Fleet) CreateSecret(ctx context.Context, o core.SealedOrder) (core.Created, error) {
	if o.Kube {
		return f.kube.CreateSecret(ctx, o)
	}
	return f.Reader.CreateSecret(ctx, o)
}

func (f *Fleet) ReplaceSecret(ctx context.Context, id, key string, value []byte, services []string) (core.SecretChange, error) {
	if f.kube.HasSecret(id) {
		return f.kube.ReplaceSecret(ctx, id, key, value, services)
	}
	return f.Reader.ReplaceSecret(ctx, id, key, value, services)
}

func (f *Fleet) ApplySecret(ctx context.Context, id string, services []string) (core.SecretChange, error) {
	if f.kube.HasSecret(id) {
		return f.kube.ApplySecret(ctx, id, services)
	}
	return f.Reader.ApplySecret(ctx, id, services)
}

func (f *Fleet) ReadConfig(ctx context.Context, id, key string) (core.ConfigFile, error) {
	if f.kube.HasConfig(id) {
		return f.kube.ReadConfig(ctx, id, key)
	}
	return f.Reader.ReadConfig(ctx, id, key)
}

func (f *Fleet) WriteConfig(ctx context.Context, id string, o core.ConfigOrder) (core.SecretChange, error) {
	if f.kube.HasConfig(id) {
		return f.kube.WriteConfig(ctx, id, o)
	}
	return f.Reader.WriteConfig(ctx, id, o)
}

func (f *Fleet) CreateVolume(ctx context.Context, o core.VolumeOrder) error {
	if o.Kube {
		return f.kube.CreateVolume(ctx, o)
	}
	return f.Reader.CreateVolume(ctx, o)
}

// DropVolume : seul un volume de Kubernetes a un « / » dans son nom.
func (f *Fleet) DropVolume(ctx context.Context, name string) error {
	if strings.Contains(name, "/") {
		return f.kube.DropVolume(ctx, name)
	}
	return f.Reader.DropVolume(ctx, name)
}

func (f *Fleet) SaveTask(ctx context.Context, id string, o core.TaskOrder) (core.Created, error) {
	if o.Kube {
		return f.kube.SaveTask(ctx, id, o)
	}
	return f.Reader.SaveTask(ctx, id, o)
}

func (f *Fleet) TurnTask(ctx context.Context, id string, t core.TaskTurn) error {
	if f.kube.Has(id) {
		return f.kube.TurnTask(ctx, id, t)
	}
	return f.Reader.TurnTask(ctx, id, t)
}

func (f *Fleet) LoginNPM(ctx context.Context, id string, l core.NPMLogin) (core.NPMAccess, error) {
	return f.keeper(id).LoginNPM(ctx, id, l)
}
func (f *Fleet) Domains(ctx context.Context, id, token string) (core.NPMState, error) {
	return f.keeper(id).Domains(ctx, id, token)
}
func (f *Fleet) SaveDomain(ctx context.Context, id string, o core.DomainOrder) error {
	return f.keeper(id).SaveDomain(ctx, id, o)
}
func (f *Fleet) SwitchDomain(ctx context.Context, id, token string, domain int, on bool) error {
	return f.keeper(id).SwitchDomain(ctx, id, token, domain, on)
}
func (f *Fleet) DropDomain(ctx context.Context, id, token string, domain int) error {
	return f.keeper(id).DropDomain(ctx, id, token, domain)
}

func (f *Fleet) SplitDomain(ctx context.Context, id string, o core.SplitOrder) error {
	return f.keeper(id).SplitDomain(ctx, id, o)
}

func (f *Fleet) trier(id string) core.Trier {
	if f.kube.Has(id) {
		return f.kube
	}
	return f.Reader
}

func (f *Fleet) StartTrial(ctx context.Context, id string, o core.TrialOrder) (core.Created, error) {
	return f.trier(id).StartTrial(ctx, id, o)
}

func (f *Fleet) NoteTrial(ctx context.Context, id string, t core.Trial) error {
	return f.trier(id).NoteTrial(ctx, id, t)
}

func (f *Fleet) keeper(id string) core.DomainKeeper {
	if f.kube.Has(id) {
		return f.kube
	}
	return f.Reader
}

func (f *Fleet) LinkKube(ctx context.Context, a core.KubeAccess) error {
	err := f.kube.LinkKube(ctx, a)
	if err == nil {
		f.mend()
	}
	return err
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

func (f *Fleet) AskDesk(ctx context.Context, a core.DeskAsk) (core.DeskSaid, error) {
	return f.kube.AskDesk(ctx, a)
}
