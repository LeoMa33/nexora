package swarm

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// sample garde la dernière mesure d'un conteneur pour calculer un débit.
type sample struct {
	at     time.Time
	cpu    uint64
	system uint64
	rx, tx uint64
}

type hostSample struct{ busy, total uint64 }

func (r *Reader) Report(ctx context.Context) (core.NodeReport, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return core.NodeReport{}, fmt.Errorf("lire l'état de Docker : %w", err)
	}
	out := core.NodeReport{
		NodeID: info.Info.Swarm.NodeID, Manager: info.Info.Swarm.ControlAvailable, At: time.Now(),
		Services: map[string]core.Usage{}, Volumes: []core.Volume{}, Containers: []core.Container{},
	}
	volumes, err := r.docker.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return core.NodeReport{}, fmt.Errorf("lire les volumes : %w", err)
	}
	for _, v := range volumes.Items {
		out.Volumes = append(out.Volumes, core.Volume{Name: v.Name, NodeID: out.NodeID, Stack: cmp.Or(v.Labels[labelStack], v.Labels[labelProject]), Driver: v.Driver})
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return core.NodeReport{}, fmt.Errorf("lire les conteneurs : %w", err)
	}

	if out.Compose, err = r.compose(ctx, out.NodeID, out.Manager, list.Items); err != nil {
		return core.NodeReport{}, err
	}

	out.Cuts, out.Moves = r.Cuts(), []core.Move{}
	if out.Manager {
		out.Moves = r.raises(ctx, out.NodeID, list.Items)
	}
	out.Locals = r.locals(ctx, out.NodeID, list.Items)
	out.Routes = r.routes(ctx, out.NodeID, info.Info.Swarm.NodeAddr, list.Items)

	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		slots = make(chan struct{}, 8)
		alive = map[string]bool{}
	)
	for _, c := range list.Items {
		service := cmp.Or(c.Labels[labelService], composeID(out.NodeID, c.Labels))
		if c.Labels[labelLocal] != "" || (service == "" && c.Labels[labelStack] == ownStack) {
			continue // relais, ou lecture d'un registre en cours
		}
		if service == "" {
			name := c.ID[:12]
			if len(c.Names) > 0 {
				name = strings.TrimPrefix(c.Names[0], "/")
			}
			out.Containers = append(out.Containers, core.Container{Name: name, Image: c.Image, State: string(c.State), NodeID: out.NodeID})
			continue
		}
		if c.State != container.StateRunning {
			continue
		}
		alive[c.ID] = true
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			usage, ok := r.usage(ctx, c.ID)
			if !ok {
				return
			}
			mu.Lock()
			out.Services[service] = out.Services[service].Add(usage)
			mu.Unlock()
		})
	}
	wg.Wait()

	r.mu.Lock()
	for id := range r.samples {
		if !alive[id] {
			delete(r.samples, id)
		}
	}
	r.mu.Unlock()
	out.Host = r.hostUsage()
	return out, nil
}

func (r *Reader) usage(ctx context.Context, id string) (core.Usage, bool) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	res, err := r.docker.ContainerStats(ctx, id, client.ContainerStatsOptions{})
	if err != nil {
		return core.Usage{}, false
	}
	defer res.Body.Close()
	var s container.StatsResponse
	if json.NewDecoder(res.Body).Decode(&s) != nil {
		return core.Usage{}, false
	}
	now := sample{at: s.Read, cpu: s.CPUStats.CPUUsage.TotalUsage, system: s.CPUStats.SystemUsage}
	for _, n := range s.Networks {
		now.rx += n.RxBytes
		now.tx += n.TxBytes
	}
	r.mu.Lock()
	before, known := r.samples[id]
	r.samples[id] = now
	r.mu.Unlock()

	usage := core.Usage{Memory: usedMemory(s.MemoryStats)}
	if !known {
		return usage, true
	}
	if now.system > before.system && now.cpu >= before.cpu {
		usage.CPU = float64(now.cpu-before.cpu) / float64(now.system-before.system) * 100
	}
	if dt := now.at.Sub(before.at).Seconds(); dt > 0 && now.rx >= before.rx && now.tx >= before.tx {
		usage.RxRate, usage.TxRate = float64(now.rx-before.rx)/dt, float64(now.tx-before.tx)/dt
	}
	return usage, true
}

// usedMemory retire le cache de fichiers, que Linux libère à la demande.
func usedMemory(m container.MemoryStats) int64 {
	cache := m.Stats["inactive_file"]
	if v, ok := m.Stats["total_inactive_file"]; ok {
		cache = v
	}
	if cache > m.Usage {
		return int64(m.Usage)
	}
	return int64(m.Usage - cache)
}

// hostUsage lit /proc : Docker n'y isole ni le processeur ni la mémoire, donc
// ces valeurs sont celles du serveur, même depuis un conteneur.
func (r *Reader) hostUsage() core.HostUsage {
	var out core.HostUsage
	if busy, total, ok := parseStat(readFile("/proc/stat")); ok {
		r.mu.Lock()
		if r.host.total > 0 && total > r.host.total && busy >= r.host.busy {
			out.CPU = float64(busy-r.host.busy) / float64(total-r.host.total) * 100
		}
		r.host = hostSample{busy, total}
		r.mu.Unlock()
	}
	mem := parseMeminfo(readFile("/proc/meminfo"))
	out.MemoryTotal = mem["MemTotal"]
	out.MemoryUsed = mem["MemTotal"] - mem["MemAvailable"]
	// La racine du conteneur est posée sur le disque qui porte les données de Docker.
	var fs syscall.Statfs_t
	if syscall.Statfs("/", &fs) == nil {
		out.DiskTotal = int64(fs.Blocks) * fs.Bsize
		out.DiskUsed = int64(fs.Blocks-fs.Bfree) * fs.Bsize
	}
	return out
}

func parseStat(text string) (busy, total uint64, ok bool) {
	line, _, _ := strings.Cut(text, "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i, f := range fields[1:9] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i != 3 && i != 4 { // idle et iowait
			busy += v
		}
	}
	return busy, total, true
}

func parseMeminfo(text string) map[string]int64 {
	out := map[string]int64{}
	for line := range strings.Lines(text) {
		name, rest, ok := strings.Cut(line, ":")
		fields := strings.Fields(rest)
		if !ok || len(fields) == 0 {
			continue
		}
		if v, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			out[name] = v * 1024
		}
	}
	return out
}
