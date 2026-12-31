package swarm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Étiquettes posées par Docker Compose sur ce qu'il crée.
const (
	labelProject  = "com.docker.compose.project"
	labelComposed = "com.docker.compose.service"
	labelOneOff   = "com.docker.compose.oneoff"
	labelNumber   = "com.docker.compose.container-number"
)

// composeID donne au service un identifiant qui survit au remplacement de ses
// conteneurs. Il est vide pour un conteneur étranger à Compose.
func composeID(node string, labels map[string]string) string {
	project, service := labels[labelProject], labels[labelComposed]
	if project == "" || service == "" || labels[labelOneOff] == "True" {
		return ""
	}
	// Compose marque aussi les images qu'il construit : un conteneur que Swarm en
	// tire porte ces étiquettes sans faire partie du projet.
	if labels[labelService] != "" {
		return ""
	}
	sum := sha256.Sum256([]byte(node + "\x00" + project + "\x00" + service))
	return "c" + hex.EncodeToString(sum[:12])
}

// compose décrit les projets Compose lancés sur ce serveur.
func (r *Reader) compose(ctx context.Context, node string, manager bool, list []container.Summary) (core.Compose, error) {
	out := core.Compose{Services: []core.Service{}, Networks: []core.Network{}, Links: []core.Link{}, Missed: []core.Link{}, Directory: []core.LinkSource{}, Calls: []core.Link{}}
	groups := map[string][]container.InspectResponse{}
	for _, c := range list {
		id := composeID(node, c.Labels)
		if id == "" {
			continue
		}
		res, err := r.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil || res.Container.Config == nil || res.Container.State == nil {
			continue // disparu entre-temps
		}
		groups[id] = append(groups[id], res.Container)
	}
	if len(groups) == 0 {
		return out, nil
	}

	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return out, fmt.Errorf("lire les réseaux : %w", err)
	}
	byName := map[string]string{}
	for _, n := range networks.Items {
		byName[n.Name] = n.ID
	}

	var sources []core.LinkSource
	used := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		svc, src := mapCompose(id, node, groups[id], r.imageEnv(ctx, groups[id][0].Image), byName, time.Now())
		svc.Exposes = append([]int{}, r.image(ctx, groups[id][0].Image).ports...)
		if c, ok := r.memory.get(recordKey(svc.Name, true)); ok {
			now := func() facets {
				joined := map[string]bool{}
				for _, x := range groups[id] {
					if x.NetworkSettings != nil {
						for name := range x.NetworkSettings.Networks {
							joined[name] = true
						}
					}
				}
				return composeFacets(c, slices.Sorted(maps.Keys(joined)))
			}
			svc.Lost = r.memory.lost(c.key(), now)
		}
		out.Services = append(out.Services, svc)
		sources = append(sources, src)
		for _, n := range svc.Networks {
			used[n] = true
		}
	}

	out.Directory = slices.Clone(sources)
	out.Calls = core.AddressCalls(sources)

	for _, n := range networks.Items {
		// Un réseau de Swarm est déjà décrit par la vue du cluster.
		if used[n.ID] && n.Scope != "swarm" {
			m := mapNetwork(n)
			m.Stack = cmp.Or(m.Stack, n.Labels[labelProject])
			out.Networks = append(out.Networks, m)
		}
	}

	// Un service Compose et un service Swarm peuvent partager un réseau.
	if manager {
		services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
		if err != nil {
			return out, fmt.Errorf("lire les services : %w", err)
		}
		for _, s := range services.Items {
			sources = append(sources, linkSource(s, core.Service{Name: s.Spec.Name, Networks: serviceNetworks(s)}))
		}
	}
	// Les liens entre services Swarm sont déjà dans la vue du cluster.
	foreign := func(l core.Link) bool { return groups[l.From] == nil && groups[l.To] == nil }
	links, missed := core.InferLinks(sources)
	core.FillCalls(out.Services, sources)
	out.Links, out.Missed = slices.DeleteFunc(links, foreign), slices.DeleteFunc(missed, foreign)
	return out, nil
}

// imageInfo est ce que l'image fixe elle-même.
type imageInfo struct {
	env    []string
	health bool
	ports  []int
}

func (r *Reader) image(ctx context.Context, image string) imageInfo {
	r.mu.Lock()
	info, ok := r.images[image]
	r.mu.Unlock()
	if ok {
		return info
	}
	res, err := r.docker.ImageInspect(ctx, image)
	if err != nil {
		return info
	}
	if c := res.Config; c != nil {
		info.env = c.Env
		for p := range c.ExposedPorts {
			number, proto, _ := strings.Cut(p, "/")
			if n, err := strconv.Atoi(number); err == nil && (proto == "" || proto == "tcp") {
				info.ports = append(info.ports, n)
			}
		}
		slices.Sort(info.ports)
		info.health = c.Healthcheck != nil && len(c.Healthcheck.Test) > 0 && c.Healthcheck.Test[0] != "NONE"
	}
	r.mu.Lock()
	r.images[image] = info
	r.mu.Unlock()
	return info
}

// imageEnv renvoie les variables fixées par l'image, à ne pas confondre avec
// celles du projet.
func (r *Reader) imageEnv(ctx context.Context, image string) []string { return r.image(ctx, image).env }

func mapCompose(id, node string, list []container.InspectResponse, defaults []string, netIDs map[string]string, now time.Time) (core.Service, core.LinkSource) {
	slices.SortFunc(list, func(a, b container.InspectResponse) int {
		return cmp.Or(cmp.Compare(number(a), number(b)), cmp.Compare(a.Name, b.Name))
	})
	// Après une mise à jour partielle, le conteneur le plus récent fait foi.
	last := slices.MaxFunc(list, func(a, b container.InspectResponse) int { return created(a).Compare(created(b)) })
	first := slices.MinFunc(list, func(a, b container.InspectResponse) int { return created(a).Compare(created(b)) })
	labels := last.Config.Labels
	out := core.Service{
		ID: id, Name: labels[labelProject] + "_" + labels[labelComposed], ShortName: labels[labelComposed], Stack: labels[labelProject],
		Orchestrator: core.KindCompose, Mode: "replicated", CreatedAt: created(first), UpdatedAt: created(last),
		Ports: []core.Port{}, Networks: []string{}, Mounts: []core.Mount{}, Env: []core.EnvVar{},
		Relaunch: core.RelaunchPlan{Mode: core.RelaunchCut}, Lost: []core.Lost{}, Releases: []core.Release{},
		Secrets: []core.FileRef{}, Configs: []core.FileRef{}, Constraints: []string{}, Tasks: []core.ServiceTask{},
	}
	out.Image, out.Digest, _ = strings.Cut(last.Config.Image, "@")
	src := core.LinkSource{ID: id, Stack: out.Stack, Names: map[string][]string{}, Known: []string{out.ShortName}}
	for _, e := range last.Config.Env {
		if !slices.Contains(defaults, e) {
			out.Env = append(out.Env, core.ParseEnv(e))
			src.Env = append(src.Env, e)
		}
	}
	for _, m := range last.Mounts {
		out.Mounts = append(out.Mounts, core.Mount{Type: string(m.Type), Source: cmp.Or(m.Name, m.Source), Target: m.Destination, ReadOnly: !m.RW})
	}
	slices.SortFunc(out.Mounts, func(a, b core.Mount) int { return cmp.Compare(a.Target, b.Target) })
	if h := last.HostConfig; h != nil {
		out.Limits = core.Limits{CPUs: float64(h.NanoCPUs) / 1e9, MemoryBytes: h.Memory}
		out.Closed = closedMode(string(h.NetworkMode))
		out.Hardened = slices.ContainsFunc(h.SecurityOpt, func(o string) bool {
			return strings.HasPrefix(o, "no-new-privileges") && !strings.HasSuffix(o, "false")
		})
		out.Privileged = h.Privileged
	}

	var states []containerState
	for _, c := range list {
		src.Known = append(src.Known, strings.TrimPrefix(c.Name, "/"))
		if c.NetworkSettings != nil {
			for name, n := range c.NetworkSettings.Networks {
				// « none » isole le conteneur : ce n'est pas un réseau partagé.
				if n == nil || name == "none" {
					continue
				}
				// Un conteneur arrêté ne désigne ses réseaux que par leur nom.
				id := cmp.Or(n.NetworkID, netIDs[name])
				if id == "" {
					continue
				}
				src.Known = append(src.Known, n.Aliases...)
				// Docker ne résout aucun nom sur ses réseaux « bridge » et « host ».
				if name != "bridge" && name != "host" {
					src.Names[id] = append(src.Names[id], out.ShortName, strings.TrimPrefix(c.Name, "/"))
					src.Names[id] = append(src.Names[id], n.Aliases...)
				}
				if !slices.Contains(out.Networks, id) {
					out.Networks = append(out.Networks, id)
				}
			}
		}
		addPorts(&out, c)
		st := readState(c, now)
		states = append(states, st)
		out.Tasks = append(out.Tasks, core.ServiceTask{ID: c.ID, Slot: number(c), NodeID: node, State: st.task, Since: st.since, Error: st.issue})
		if out.Issue == "" {
			out.Issue = st.issue
		}
	}
	slices.Sort(out.Networks)
	slices.SortFunc(out.Ports, func(a, b core.Port) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Published, b.Published), cmp.Compare(a.Protocol, b.Protocol))
	})
	out.State, out.Desired, out.Running = summarize(states)
	return out, src
}

func number(c container.InspectResponse) int {
	n, _ := strconv.Atoi(c.Config.Labels[labelNumber])
	return n
}

func created(c container.InspectResponse) time.Time { return moment(c.Created) }

func moment(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func addPorts(out *core.Service, c container.InspectResponse) {
	var ports network.PortMap
	if c.State.Running && c.NetworkSettings != nil {
		ports = c.NetworkSettings.Ports
	} else if c.HostConfig != nil {
		ports = c.HostConfig.PortBindings
	}
	for port, bindings := range ports {
		p := core.Port{Target: int(port.Num()), Protocol: string(port.Proto()), Mode: "host"}
		if len(bindings) == 0 && !slices.ContainsFunc(out.Ports, func(o core.Port) bool { return o.Target == p.Target && o.Protocol == p.Protocol }) {
			out.Ports = append(out.Ports, p)
		}
		for _, b := range bindings {
			p.Published, _ = strconv.Atoi(b.HostPort)
			p.Address = ""
			// 0.0.0.0 et :: désignent toutes les adresses du serveur.
			if b.HostIP.IsValid() && !b.HostIP.IsUnspecified() {
				p.Address = b.HostIP.String()
			}
			p.Local = b.HostIP.IsLoopback()
			if !slices.Contains(out.Ports, p) {
				out.Ports = append(out.Ports, p)
			}
		}
	}
}

type containerState struct {
	state       core.ServiceState
	task, issue string
	since       time.Time
}

// readState traduit l'état d'un conteneur. Un conteneur arrêté à la main se
// termine par 0, 130, 137 ou 143 : ce n'est pas une panne.
func readState(c container.InspectResponse, now time.Time) containerState {
	s := c.State
	out := containerState{state: core.StateOK, task: "running", since: moment(s.StartedAt)}
	switch {
	case s.Restarting:
		out.state, out.task, out.since = core.StateDown, "failed", moment(s.FinishedAt)
		out.issue = fmt.Sprintf("Redémarre en boucle, dernier code de sortie : %d", s.ExitCode)
	case s.Paused:
		out.state, out.task = core.StateStopped, "paused"
	case s.Running && s.Health != nil && s.Health.Status == container.Unhealthy:
		out.state, out.issue = core.StateDegraded, "Le contrôle de santé échoue"
	case s.Running && s.Health != nil && s.Health.Status == container.Starting:
		out.state, out.task = core.StateStarting, "starting"
	case s.Running && c.RestartCount >= 2 && now.Sub(out.since) < time.Minute:
		out.state, out.issue = core.StateDegraded, fmt.Sprintf("A redémarré %d fois", c.RestartCount)
	case s.Running:
	case s.OOMKilled:
		out.state, out.task, out.since = core.StateDown, "failed", moment(s.FinishedAt)
		out.issue = "Arrêté par manque de mémoire"
	case s.Status == container.StateCreated && s.Error == "":
		out.state, out.task, out.since = core.StateStopped, "new", created(c)
	case s.Error != "" || !slices.Contains([]int{0, 130, 137, 143}, s.ExitCode):
		out.state, out.task, out.since = core.StateDown, "failed", moment(s.FinishedAt)
		out.issue = cmp.Or(s.Error, fmt.Sprintf("Arrêté avec le code de sortie %d", s.ExitCode))
	default:
		out.state, out.task, out.since = core.StateStopped, "shutdown", moment(s.FinishedAt)
	}
	return out
}

func summarize(list []containerState) (state core.ServiceState, desired, running int) {
	counts := map[core.ServiceState]int{}
	for _, c := range list {
		counts[c.state]++
	}
	desired = len(list) - counts[core.StateStopped]
	running = counts[core.StateOK] + counts[core.StateDegraded] + counts[core.StateStarting]
	switch {
	case desired == 0:
		return core.StateStopped, desired, running
	case counts[core.StateDown] == desired:
		return core.StateDown, desired, running
	case counts[core.StateDown]+counts[core.StateDegraded] > 0:
		return core.StateDegraded, desired, running
	case counts[core.StateStarting] > 0:
		return core.StateStarting, desired, running
	}
	return core.StateOK, desired, running
}

// composeLogs réunit les logs des conteneurs d'un service Compose.
func (r *Reader) composeLogs(ctx context.Context, id string, opts core.LogOptions, emit func(core.LogLine) error) error {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found bool
	)
	for _, c := range list.Items {
		if composeID(info.Info.Swarm.NodeID, c.Labels) != id {
			continue
		}
		found = true
		wg.Go(func() {
			send := func(l core.LogLine) error {
				l.TaskID = c.ID
				err := emit(l)
				if err != nil {
					cancel()
				}
				return err
			}
			_ = r.containerLogs(ctx, c.ID, opts, &lineWriter{stream: "stdout", mu: &mu, emit: send}, &lineWriter{stream: "stderr", mu: &mu, emit: send})
		})
	}
	if !found {
		return core.ErrNotFound
	}
	wg.Wait()
	return nil
}

func (r *Reader) containerLogs(ctx context.Context, id string, opts core.LogOptions, out, errs io.Writer) error {
	res, err := r.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	stream, err := r.docker.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Timestamps: true, Follow: opts.Follow, Tail: strconv.Itoa(opts.Tail),
	})
	if err != nil {
		return err
	}
	defer stream.Close()
	if res.Container.Config != nil && res.Container.Config.Tty {
		_, err = io.Copy(out, stream)
	} else {
		_, err = stdcopy.StdCopy(out, errs, stream)
	}
	return err
}
