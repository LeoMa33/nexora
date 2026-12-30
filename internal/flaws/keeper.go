package flaws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

// Status dit où en est la recherche pour une image en service.
type Status struct {
	Image    string   `json:"image"`
	Services []string `json:"services"`
	State    string   `json:"state" enum:"never,waiting,running,done,failed"`
	Error    string   `json:"error"`
	// Result est la dernière recherche réussie.
	Result *core.Scan `json:"result,omitempty"`
}

type job struct {
	image, node string
	pull        bool // l'image n'est que dans Kubernetes
}

// Keeper cherche une image à la fois et garde les résultats.
type Keeper struct {
	Store *store.Store
	Infra *state.Store
	// Accounts donne le compte d'un registre privé.
	Accounts interface {
		For(ctx context.Context, image string) (*core.RegistryAuth, error)
	}

	mu      sync.Mutex
	queue   []job
	current string
	failed  map[string]string
	wake    chan struct{}
	once    sync.Once
}

func (k *Keeper) signal() chan struct{} {
	k.once.Do(func() { k.wake, k.failed = make(chan struct{}, 1), map[string]string{} })
	return k.wake
}

// name désigne une image par son contenu exact quand il est connu : la même
// étiquette peut changer d'image.
func name(s core.Service) string {
	if s.Digest != "" {
		return s.Image + "@" + s.Digest
	}
	return s.Image
}

// where est le serveur sur lequel l'image est présente.
func where(s core.Service) string {
	for _, t := range s.Tasks {
		if t.State == "running" && t.NodeID != "" {
			return t.NodeID
		}
	}
	return ""
}

// List donne l'état de chaque image en service.
func (k *Keeper) List(ctx context.Context) ([]Status, error) {
	k.signal()
	rows, err := k.Store.ListScans(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]*core.Scan{}
	for _, r := range rows {
		var s core.Scan
		if json.Unmarshal(r.Result, &s) == nil {
			known[r.Image] = &s
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []Status{}
	for _, s := range k.Infra.View().Services {
		if s.Image == "" {
			continue
		}
		n := name(s)
		if i := slices.IndexFunc(out, func(x Status) bool { return x.Image == n }); i >= 0 {
			out[i].Services = append(out[i].Services, s.Name)
			continue
		}
		x := Status{Image: n, Services: []string{s.Name}, State: "never", Result: known[n], Error: k.failed[n]}
		switch {
		case k.current == n:
			x.State = "running"
		case slices.ContainsFunc(k.queue, func(j job) bool { return j.image == n }):
			x.State = "waiting"
		case x.Error != "":
			x.State = "failed"
		case x.Result != nil:
			x.State = "done"
		}
		out = append(out, x)
	}
	return out, nil
}

// Ask met des images en file. Seules celles des services sont acceptées.
func (k *Keeper) Ask(images []string) error {
	wake := k.signal()
	services := k.Infra.View().Services
	docker := func(s core.Service) bool { return s.Orchestrator != core.KindKubernetes }
	k.mu.Lock()
	defer k.mu.Unlock()
	added := false
	for _, n := range images {
		i := slices.IndexFunc(services, func(s core.Service) bool { return name(s) == n && docker(s) && where(s) != "" })
		if i < 0 {
			i = slices.IndexFunc(services, func(s core.Service) bool { return name(s) == n })
		}
		if i < 0 || k.current == n || slices.ContainsFunc(k.queue, func(j job) bool { return j.image == n }) {
			continue
		}
		delete(k.failed, n)
		if docker(services[i]) {
			k.queue = append(k.queue, job{image: n, node: where(services[i])})
		} else {
			k.queue = append(k.queue, job{image: n, pull: true})
		}
		added = true
	}
	if !added {
		return core.Refusal("Aucune de ces images n'est à vérifier : elles ne servent plus, ou la recherche est déjà en cours.")
	}
	select {
	case wake <- struct{}{}:
	default:
	}
	return nil
}

func (k *Keeper) Run(ctx context.Context) {
	wake := k.signal()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		nodes := map[string]bool{}
		for {
			j, ok := k.next()
			if !ok {
				break
			}
			nodes[j.node] = true
			k.scan(ctx, j)
		}
		for n := range nodes {
			if err := k.Infra.EndScans(ctx, n); err != nil {
				slog.Warn("rendre la place de la recherche de failles", "erreur", err)
			}
		}
		if err := k.Store.DropOldScans(ctx, time.Now().Add(-90*24*time.Hour).Unix()); err != nil {
			slog.Warn("oublier les vieux résultats", "erreur", err)
		}
	}
}

func (k *Keeper) next() (job, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.current = ""
	if len(k.queue) == 0 {
		return job{}, false
	}
	j := k.queue[0]
	k.queue = k.queue[1:]
	k.current = j.image
	return j, true
}

func (k *Keeper) scan(ctx context.Context, j job) {
	o := core.ScanOrder{Image: j.image, Pull: j.pull}
	var err error
	if j.pull {
		o.Auth, err = k.Accounts.For(ctx, j.image)
	}
	var r core.Scan
	if err == nil {
		r, err = k.Infra.Scan(ctx, j.node, o)
	}
	if err == nil {
		r.Image, r.At = j.image, time.Now()
		var b []byte
		if b, err = json.Marshal(r); err == nil {
			err = k.Store.SaveScan(ctx, db.SaveScanParams{Image: j.image, At: r.At.Unix(), Result: b})
		}
	}
	if err == nil {
		return
	}
	var said core.Refusal
	text := "La recherche a échoué. Le détail est dans les logs de Nexora."
	if errors.As(err, &said) {
		text = said.Error()
	} else {
		slog.Error("chercher des failles", "image", j.image, "erreur", err)
	}
	k.mu.Lock()
	k.failed[j.image] = text
	k.mu.Unlock()
}
