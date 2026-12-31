// Package swarm lit un cluster Docker Swarm et les projets Compose de ses
// serveurs, et remplace des secrets. Il n'est utilisé que par l'agent.
package swarm

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelStack       = "com.docker.stack.namespace"
	labelService     = "com.docker.swarm.service.id"
	labelServiceName = "com.docker.swarm.service.name"
	maxTasks         = 12
)

var capabilities = []core.Capability{
	core.CapLogs, core.CapMetrics, core.CapStacks, core.CapSecrets,
	core.CapConfigs, core.CapNetworks, core.CapVolumes,
}

// Reader implémente core.ClusterReader avec l'API Docker.
type Reader struct {
	docker *client.Client

	mu      sync.Mutex
	samples map[string]sample
	host    hostSample
	images  map[string]imageInfo

	ops sync.Mutex // une modification à la fois
	npm map[string]routeCache

	secrets secretWork
	memory  *memory
	vault   vaultWork
	exits   exits
	raise   raising
}

func New() (*Reader, error) {
	docker, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	r := &Reader{docker: docker, samples: map[string]sample{}, images: map[string]imageInfo{}, npm: map[string]routeCache{}, secrets: secretWork{pending: map[string][]byte{}}}
	r.memory = newMemory(hostDisk{r})
	return r, nil
}

var (
	_ core.ClusterReader = (*Reader)(nil)
	_ core.SecretWriter  = (*Reader)(nil)
)

func (r *Reader) Cluster(ctx context.Context) (core.Cluster, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return core.Cluster{}, fmt.Errorf("lire l'état de Docker : %w", err)
	}
	if !info.Info.Swarm.ControlAvailable {
		return core.Cluster{}, core.ErrNotManager
	}

	var (
		services client.ServiceListResult
		tasks    client.TaskListResult
		nodes    client.NodeListResult
		networks client.NetworkListResult
		secrets  client.SecretListResult
		configs  client.ConfigListResult
	)
	err = parallel(
		func() (err error) {
			services, err = r.docker.ServiceList(ctx, client.ServiceListOptions{Status: true})
			return
		},
		func() (err error) { tasks, err = r.docker.TaskList(ctx, client.TaskListOptions{}); return },
		func() (err error) { nodes, err = r.docker.NodeList(ctx, client.NodeListOptions{}); return },
		func() (err error) { networks, err = r.docker.NetworkList(ctx, client.NetworkListOptions{}); return },
		func() (err error) { secrets, err = r.docker.SecretList(ctx, client.SecretListOptions{}); return },
		func() (err error) { configs, err = r.docker.ConfigList(ctx, client.ConfigListOptions{}); return },
	)
	if err != nil {
		return core.Cluster{}, fmt.Errorf("lire le cluster Swarm : %w", err)
	}

	out := core.Cluster{
		Orchestrator: core.Orchestrator{Kind: core.KindSwarm, Name: "Docker Swarm", Version: info.Info.ServerVersion, Capabilities: capabilities},
		Nodes:        []core.Node{}, Services: []core.Service{}, Networks: []core.Network{},
		Secrets: []core.Sealed{}, Configs: []core.Sealed{}, Locals: []core.Local{},
	}
	// Un relais n'est pas un service à montrer : c'est un accès de sa cible.
	services.Items = slices.DeleteFunc(services.Items, func(s swarm.Service) bool {
		l, ok := localOf(s.Spec.Labels)
		if ok {
			out.Locals = append(out.Locals, l)
		}
		return ok
	})
	for _, n := range nodes.Items {
		out.Nodes = append(out.Nodes, mapNode(n))
	}

	ingress := map[string]bool{}
	for _, n := range networks.Items {
		// Les réseaux locaux de chaque machine n'appartiennent pas au cluster.
		if n.Scope != "swarm" {
			continue
		}
		ingress[n.ID] = n.Ingress
		out.Networks = append(out.Networks, mapNetwork(n))
	}
	byService := map[string][]swarm.Task{}
	for _, t := range tasks.Items {
		byService[t.ServiceID] = append(byService[t.ServiceID], t)
	}
	sources := make([]core.LinkSource, 0, len(services.Items))
	for _, s := range services.Items {
		svc := mapService(s, byService[s.ID], ingress, time.Now())
		svc.Relaunch = relaunchOf(s.Spec, r.imageHealth(ctx, s.Spec))
		svc.Trial = trialOf(s.Spec.Labels)
		svc.Exposes = append([]int{}, r.image(ctx, s.Spec.TaskTemplate.ContainerSpec.Image).ports...)
		for _, n := range networks.Items {
			if n.Scope != "swarm" && slices.Contains(svc.Networks, n.ID) {
				svc.Closed = closedMode(n.Name)
			}
		}
		out.Services = append(out.Services, svc)
		sources = append(sources, linkSource(s, svc))
	}
	known := names{networks: map[string]string{}, secrets: baseNames(secrets.Items)}
	for _, n := range networks.Items {
		known.networks[n.ID] = n.Name
	}
	for i, s := range services.Items {
		out.Services[i].Lost = r.memory.lost(recordKey(s.Spec.Name, false), func() facets { return facetsOf(s.Spec, known) })
		if c := s.Spec.TaskTemplate.ContainerSpec; c != nil && !isOwn(s.Spec.Name, s.Spec.Labels) {
			out.Services[i].Releases = r.memory.releases(s.Spec.Name, s.Spec.Labels[labelStack], c.Image, s.UpdatedAt)
		}
	}
	out.Absent = r.memory.absent(services.Items)
	secretNames := map[string]string{}
	for _, f := range families(secrets.Items) {
		out.Secrets = append(out.Secrets, f.sealed(services.Items))
		for _, m := range f.members {
			secretNames[m.Spec.Name] = f.base
		}
	}
	// Les versions d'un secret sont une affaire interne : montrer un seul nom.
	for i := range out.Services {
		for j, ref := range out.Services[i].Secrets {
			if base, ok := secretNames[ref.Name]; ok {
				out.Services[i].Secrets[j].Name = base
			}
		}
	}
	configNames := map[string]string{}
	for _, f := range configFamilies(configs.Items) {
		out.Configs = append(out.Configs, f.sealed(services.Items))
		for _, c := range f.list {
			configNames[c.Spec.Name] = f.base
		}
	}
	for i := range out.Services {
		for j, ref := range out.Services[i].Configs {
			out.Services[i].Configs[j].Name = cmp.Or(configNames[ref.Name], ref.Name)
		}
	}
	out.Links, out.Missed = core.InferLinks(sources)
	core.FillCalls(out.Services, sources)
	out.Directory = sources
	out.Calls = core.AddressCalls(sources)

	slices.SortFunc(out.Services, func(a, b core.Service) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Nodes, func(a, b core.Node) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Networks, func(a, b core.Network) int { return cmp.Compare(a.Name, b.Name) })
	byName := func(a, b core.Sealed) int { return cmp.Compare(a.Name, b.Name) }
	slices.SortFunc(out.Secrets, byName)
	slices.SortFunc(out.Configs, byName)
	return out, nil
}

func mapNode(n swarm.Node) core.Node {
	res := n.Description.Resources
	return core.Node{
		ID: n.ID, Name: n.Description.Hostname, Role: string(n.Spec.Role),
		Leader:    n.ManagerStatus != nil && n.ManagerStatus.Leader,
		Ready:     n.Status.State == swarm.NodeStateReady,
		Available: string(n.Spec.Availability), Engine: n.Description.Engine.EngineVersion,
		Platform: n.Description.Platform.OS + "/" + n.Description.Platform.Architecture,
		CPUs:     int(res.NanoCPUs / 1e9), MemoryBytes: res.MemoryBytes,
	}
}

func mapNetwork(n network.Summary) core.Network {
	_, encrypted := n.Options["encrypted"]
	return core.Network{
		ID: n.ID, Name: n.Name, Stack: n.Labels[labelStack], Driver: n.Driver, Scope: n.Scope,
		Internal: n.Internal, Attachable: n.Attachable, Ingress: n.Ingress, Encrypted: encrypted,
	}
}

func mapService(s swarm.Service, tasks []swarm.Task, ingress map[string]bool, now time.Time) core.Service {
	spec := s.Spec
	out := core.Service{
		ID: s.ID, Name: spec.Name, ShortName: spec.Name, Stack: spec.Labels[labelStack],
		Orchestrator: core.KindSwarm, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		Ports: []core.Port{}, Networks: []string{}, Mounts: []core.Mount{}, Env: []core.EnvVar{},
		Secrets: []core.FileRef{}, Configs: []core.FileRef{}, Constraints: []string{}, Tasks: []core.ServiceTask{}, Lost: []core.Lost{}, Releases: []core.Release{},
	}
	if out.Stack != "" {
		out.ShortName = strings.TrimPrefix(spec.Name, out.Stack+"_")
	}

	if c := spec.TaskTemplate.ContainerSpec; c != nil {
		out.Image, out.Digest, _ = strings.Cut(c.Image, "@")
		out.Hardened = c.Privileges != nil && c.Privileges.NoNewPrivileges
		for _, e := range c.Env {
			out.Env = append(out.Env, core.ParseEnv(e))
		}
		for _, m := range c.Mounts {
			out.Mounts = append(out.Mounts, core.Mount{Type: string(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly})
		}
		for _, x := range c.Secrets {
			ref := core.FileRef{Name: x.SecretName}
			if x.File != nil {
				ref.Path = filePath("/run/secrets/", x.File.Name)
			}
			out.Secrets = append(out.Secrets, ref)
		}
		for _, x := range c.Configs {
			ref := core.FileRef{Name: x.ConfigName}
			if x.File != nil {
				ref.Path = filePath("/", x.File.Name)
			}
			out.Configs = append(out.Configs, ref)
		}
	}
	if p := s.PreviousSpec; p != nil && p.TaskTemplate.ContainerSpec != nil {
		out.Previous, _, _ = strings.Cut(p.TaskTemplate.ContainerSpec.Image, "@")
	}
	if p := spec.TaskTemplate.Placement; p != nil && p.Constraints != nil {
		out.Constraints = p.Constraints
	}
	if res := spec.TaskTemplate.Resources; res != nil && res.Limits != nil {
		out.Limits = core.Limits{CPUs: float64(res.Limits.NanoCPUs) / 1e9, MemoryBytes: res.Limits.MemoryBytes}
	}
	for _, p := range s.Endpoint.Ports {
		out.Ports = append(out.Ports, core.Port{Target: int(p.TargetPort), Published: int(p.PublishedPort), Protocol: string(p.Protocol), Mode: string(p.PublishMode)})
	}
	for _, n := range serviceNetworks(s) {
		if !ingress[n] {
			out.Networks = append(out.Networks, n)
		}
	}

	replicas := core.Replicas{}
	switch m := spec.Mode; {
	case m.Global != nil:
		out.Mode = "global"
	case m.ReplicatedJob != nil:
		out.Mode, replicas.Job = "replicated-job", true
	case m.GlobalJob != nil:
		out.Mode, replicas.Job = "global-job", true
	default:
		out.Mode = "replicated"
	}
	if st := s.ServiceStatus; st != nil {
		out.Desired, out.Running = int(st.DesiredTasks), int(st.RunningTasks)
		replicas.Completed = int(st.CompletedTasks)
	}
	replicas.Desired, replicas.Running = out.Desired, out.Running
	paused := ""
	if u := s.UpdateStatus; u != nil {
		replicas.Updating = u.State == swarm.UpdateStateUpdating || u.State == swarm.UpdateStateRollbackStarted
		if u.State == swarm.UpdateStatePaused || u.State == swarm.UpdateStateRollbackPaused {
			paused = u.Message
		}
		if u.State == swarm.UpdateStateRollbackCompleted {
			paused = undone(s, lastFailure(tasks))
		}
	}

	slices.SortFunc(tasks, func(a, b swarm.Task) int { return b.Status.Timestamp.Compare(a.Status.Timestamp) })
	reason := ""
	for _, t := range tasks {
		at, failure := t.Status.Timestamp, t.Status.Err
		switch t.Status.State {
		case swarm.TaskStateFailed, swarm.TaskStateRejected:
			replicas.Failures = append(replicas.Failures, at)
			if !core.IsRecent(at, now) {
				failure = ""
			}
		case swarm.TaskStateRunning:
			if at.After(replicas.LastStart) {
				replicas.LastStart = at
			}
			failure = ""
		case swarm.TaskStateNew, swarm.TaskStateAllocated, swarm.TaskStatePending, swarm.TaskStateAssigned,
			swarm.TaskStateAccepted, swarm.TaskStatePreparing, swarm.TaskStateReady, swarm.TaskStateStarting:
			// Une réplique sans serveur capable de l'accueillir attend avec une erreur.
			if t.DesiredState == swarm.TaskStateRunning && failure == "" {
				replicas.Launching++
			}
		}
		if reason == "" {
			reason = failure
		}
		if len(out.Tasks) < maxTasks || t.DesiredState == swarm.TaskStateRunning {
			out.Tasks = append(out.Tasks, core.ServiceTask{ID: t.ID, Slot: t.Slot, NodeID: t.NodeID, State: string(t.Status.State), Since: at, Error: t.Status.Err})
		}
	}
	out.State = replicas.Evaluate(now)
	out.Undone = paused != ""
	if out.Issue = paused; out.Issue == "" && out.State != core.StateOK && out.State != core.StateStopped {
		out.Issue = reason
	}
	if replicas.Job {
		out.Task = taskOf(s, tasks, now)
		out.State, out.Issue = out.Task.State(out.Tasks)
	}
	return out
}

func filePath(dir, name string) string {
	if strings.HasPrefix(name, "/") {
		return name
	}
	return dir + name
}

func serviceNetworks(s swarm.Service) []string {
	ids := []string{}
	for _, n := range s.Spec.TaskTemplate.Networks {
		ids = append(ids, n.Target)
	}
	for _, v := range s.Endpoint.VirtualIPs {
		if !slices.Contains(ids, v.NetworkID) {
			ids = append(ids, v.NetworkID)
		}
	}
	return ids
}

func linkSource(s swarm.Service, svc core.Service) core.LinkSource {
	src := core.LinkSource{ID: s.ID, Stack: s.Spec.Labels[labelStack], Names: map[string][]string{}, Known: slices.Compact([]string{svc.Name, svc.ShortName})}
	for _, n := range svc.Networks {
		src.Names[n] = []string{svc.Name}
	}
	for _, n := range s.Spec.TaskTemplate.Networks {
		src.Known = append(src.Known, n.Aliases...)
		if _, ok := src.Names[n.Target]; ok {
			src.Names[n.Target] = append(src.Names[n.Target], n.Aliases...)
		}
	}
	if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
		src.Env = c.Env
	}
	return src
}

func parallel(calls ...func() error) error {
	errs := make(chan error, len(calls))
	for _, call := range calls {
		go func() { errs <- call() }()
	}
	var first error
	for range calls {
		if err := <-errs; err != nil && first == nil {
			first = err
		}
	}
	return first
}

// relevant liste les événements Docker qui changent la vue. Les autres, comme
// les exec des contrôles de santé, arrivent en continu et sont ignorés.
var relevant = []string{"create", "update", "remove", "destroy", "start", "die", "health_status: healthy", "health_status: unhealthy"}

func (r *Reader) Watch(ctx context.Context, changed func()) error {
	filters := client.Filters{}.
		Add("type", "service", "node", "secret", "config", "network", "volume", "container")
	stream := r.docker.Events(ctx, client.EventsListOptions{Filters: filters})
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-stream.Err:
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("suivre les événements Docker : %w", err)
		case m := <-stream.Messages:
			if slices.Contains(relevant, string(m.Action)) {
				changed()
			}
		}
	}
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}
