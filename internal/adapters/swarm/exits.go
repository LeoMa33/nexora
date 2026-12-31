package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/firewall"
	"github.com/LeoMa33/nexora/internal/hostprog"
)

const gatewayNetwork = "docker_gwbridge" // sortie des conteneurs qui n'ont que des réseaux de Swarm

// exits retient quels services sont privés d'Internet ici. Le programme hôte
// garde la liste sur le disque ; l'agent lui dit seulement où sont les conteneurs.
type exits struct {
	mu   sync.Mutex
	cuts []core.Cut
	sent string // dernière place connue des conteneurs, une fois transmise
	bad  string
	one  sync.Mutex // un envoi à la fois
}

// Cuts liste les services de Docker privés d'Internet sur ce serveur.
func (r *Reader) Cuts() []core.Cut {
	r.exits.mu.Lock()
	defer r.exits.mu.Unlock()
	out := append([]core.Cut{}, r.exits.cuts...)
	for i := range out {
		out[i].Problem = r.exits.bad
	}
	return out
}

func (r *Reader) readCuts(ctx context.Context) {
	image, _, err := hostprog.Running(ctx, r.docker)
	if err != nil || image == "" {
		return
	}
	if err := r.askExits(ctx, firewall.ExitOrder{}); err != nil {
		slog.Error("lire les sorties", "erreur", err)
	}
}

func (r *Reader) askExits(ctx context.Context, o firewall.ExitOrder) error {
	a, err := hostprog.Ask(ctx, r.docker, "exits", o)
	r.exits.mu.Lock()
	defer r.exits.mu.Unlock()
	if err != nil {
		r.exits.bad = "Le pare-feu ne répond pas : la coupure n'est peut-être plus en place."
		return err
	}
	r.exits.cuts, r.exits.bad = a.Exits.Cuts, ""
	return nil
}

// Guard suit les conteneurs des services privés d'Internet : leur adresse
// change à chaque relance.
func (r *Reader) Guard(ctx context.Context) {
	kick := make(chan struct{}, 1)
	go func() {
		filters := client.Filters{}.Add("type", "container", "network").Add("event", "start", "connect")
		for ctx.Err() == nil {
			stream := r.docker.Events(ctx, client.EventsListOptions{Filters: filters})
			for open := true; open; {
				select {
				case <-stream.Messages:
					select {
					case kick <- struct{}{}:
					default:
					}
				case <-stream.Err:
					open = false
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	last := ""
	for {
		problem := ""
		if err := r.place(ctx, false); err != nil && ctx.Err() == nil {
			problem = err.Error()
		}
		if problem != last && problem != "" {
			slog.Error("suivre les services privés d'Internet", "erreur", problem)
		}
		last = problem
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-tick.C:
		}
	}
}

// place dit au programme hôte où tournent les services privés d'Internet.
func (r *Reader) place(ctx context.Context, force bool) error {
	r.exits.one.Lock()
	defer r.exits.one.Unlock()
	r.exits.mu.Lock()
	cuts, sent, bad := r.exits.cuts, r.exits.sent, r.exits.bad
	r.exits.mu.Unlock()
	if len(cuts) == 0 {
		return nil
	}
	places, err := r.places(ctx, cuts)
	if err != nil {
		return err
	}
	text, _ := json.Marshal(places)
	if string(text) == sent && bad == "" && !force {
		return nil
	}
	if err := r.askExits(ctx, firewall.ExitOrder{Places: places}); err != nil {
		return err
	}
	r.exits.mu.Lock()
	r.exits.sent = string(text)
	r.exits.mu.Unlock()
	return nil
}

// places donne les adresses des conteneurs de chaque service de la liste.
func (r *Reader) places(ctx context.Context, cuts []core.Cut) (map[string][]string, error) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	doors := map[string][]string{}
	if n, err := r.docker.NetworkInspect(ctx, gatewayNetwork, client.NetworkInspectOptions{}); err == nil {
		for id, e := range n.Network.Containers {
			if e.IPv4Address.IsValid() {
				doors[id] = append(doors[id], e.IPv4Address.Addr().String())
			}
			if e.IPv6Address.IsValid() {
				doors[id] = append(doors[id], e.IPv6Address.Addr().String())
			}
		}
	}
	out := map[string][]string{}
	for _, c := range list.Items {
		for _, x := range cuts {
			if !owns(x, c.Labels) {
				continue
			}
			key := firewall.CutKey(x)
			out[key] = append(out[key], doors[c.ID]...)
			if c.NetworkSettings == nil {
				continue
			}
			for _, n := range c.NetworkSettings.Networks {
				if n == nil {
					continue
				}
				if n.IPAddress.IsValid() {
					out[key] = append(out[key], n.IPAddress.String())
				}
				if n.GlobalIPv6Address.IsValid() {
					out[key] = append(out[key], n.GlobalIPv6Address.String())
				}
			}
		}
	}
	for _, key := range slices.Collect(maps.Keys(out)) {
		slices.Sort(out[key])
		out[key] = slices.Compact(out[key])
	}
	return out, nil
}

// owns dit si un conteneur appartient à un service, ou à sa version à l'essai.
func owns(x core.Cut, labels map[string]string) bool {
	if x.Compose {
		return labels[labelService] == "" && labels[labelProject] != "" && labels[labelProject]+"_"+labels[labelComposed] == x.Name
	}
	return labels[labelServiceName] != "" && strings.TrimSuffix(labels[labelServiceName], core.TrialSuffix) == x.Name
}

// SetInternet coupe ou rend Internet à un service de Docker, sans le relancer.
func (r *Reader) SetInternet(ctx context.Context, o core.InternetOrder) error {
	allow, err := core.CheckOutlets(o.Allow)
	if err != nil {
		return err
	}
	me := core.Cut{Name: o.Name, Compose: o.Compose, Allow: allow}
	if o.Name == "" {
		return core.ErrNotFound
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	if o.Cut {
		list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
		if err != nil {
			return err
		}
		if slices.ContainsFunc(list.Items, func(c container.Summary) bool { return owns(me, c.Labels) && c.HostConfig.NetworkMode == "host" }) {
			return core.Refusal("Ce service utilise directement le réseau du serveur : ce qu'il envoie ne se distingue pas du reste.")
		}
		if err := r.needHost(ctx); err != nil {
			return err
		}
	} else if len(r.Cuts()) == 0 {
		return nil
	}
	same := func(c core.Cut) bool { return c.Name == me.Name && c.Compose == me.Compose }
	cuts := slices.DeleteFunc(r.Cuts(), same)
	if o.Cut {
		cuts = append(cuts, me)
	}
	for i := range cuts {
		cuts[i].Problem = ""
	}
	places, err := r.places(ctx, cuts)
	if err != nil {
		return err
	}
	if err := r.askExits(ctx, firewall.ExitOrder{Cuts: cuts, Clear: len(cuts) == 0, Places: places}); err != nil {
		var said core.Refusal
		if errors.As(err, &said) {
			return err
		}
		return errors.Join(core.Refusal("Le pare-feu n'a pas pu poser cette règle sur le serveur."), err)
	}
	return nil
}

// SetCallers n'a pas de sens ici : dans Docker, ce sont les réseaux qui
// séparent les services.
func (r *Reader) SetCallers(context.Context, core.CallersOrder) error {
	return core.Refusal("Dans Docker, ce sont les réseaux qui décident quels services se joignent.")
}

// needHost lance le programme hôte s'il ne tourne pas.
func (r *Reader) needHost(ctx context.Context) error {
	image, _, err := hostprog.Running(ctx, r.docker)
	if err != nil || image != "" {
		return err
	}
	if err := r.turnFirewall(ctx, core.FirewallOn, core.FirewallOrder{}); err != nil {
		return err
	}
	return r.askExits(ctx, firewall.ExitOrder{}) // des coupures ont pu rester d'avant
}

// Resolve cherche des adresses depuis le serveur, pour Kubernetes.
func (r *Reader) Resolve(ctx context.Context, hosts []string) (map[string][]string, error) {
	a, err := hostprog.Ask(ctx, r.docker, "resolve", hosts)
	return a.Found, err
}

// NeedResolve prépare ce que Resolve utilise.
func (r *Reader) NeedResolve(ctx context.Context) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	return r.needHost(ctx)
}
