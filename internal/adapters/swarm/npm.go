package swarm

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/npm"
)

const routesEvery = 15 * time.Second

type routeCache struct {
	at     time.Time
	routes []core.Route
}

func (r *Reader) isNPM(ctx context.Context, c container.Summary) bool {
	return strings.Contains(c.Image, "nginx-proxy-manager") ||
		slices.ContainsFunc(r.imageEnv(ctx, c.ImageID), func(e string) bool { return strings.HasPrefix(e, "NPM_BUILD_VERSION=") })
}

// routes lit les redirections des NPM lancés sur ce serveur.
func (r *Reader) routes(ctx context.Context, node, addr string, list []container.Summary) []core.Route {
	out := []core.Route{}
	alive := map[string]bool{}
	var host []string
	for _, c := range list {
		from := cmp.Or(c.Labels[labelService], composeID(node, c.Labels))
		if from == "" || c.State != container.StateRunning || !r.isNPM(ctx, c) {
			continue
		}
		alive[c.ID] = true
		r.mu.Lock()
		last := r.npm[c.ID]
		r.mu.Unlock()
		if time.Since(last.at) > routesEvery {
			if host == nil {
				host = r.hostNames(ctx, addr)
			}
			routes, err := r.readNPM(ctx, c.ID)
			if err != nil {
				slog.Warn("lire les redirections de NPM", "erreur", err)
				routes = last.routes
			}
			for i := range routes {
				routes[i].From = from
				ip := net.ParseIP(routes[i].Host)
				loop := routes[i].Host == "localhost" || (ip != nil && ip.IsLoopback())
				routes[i].Loopback = loop && c.HostConfig.NetworkMode == "host"
				routes[i].OnHost = routes[i].Loopback || slices.Contains(host, routes[i].Host)
			}
			last = routeCache{time.Now(), routes}
			r.mu.Lock()
			r.npm[c.ID] = last
			r.mu.Unlock()
		}
		out = append(out, last.routes...)
	}
	r.mu.Lock()
	for id := range r.npm {
		if !alive[id] {
			delete(r.npm, id)
		}
	}
	r.mu.Unlock()
	slices.SortFunc(out, func(a, b core.Route) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port), slices.Compare(a.Entries, b.Entries))
	})
	return out
}

// HostNames réunit les adresses de ce serveur.
func (r *Reader) HostNames(ctx context.Context) []string {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil
	}
	return r.hostNames(ctx, info.Info.Swarm.NodeAddr)
}

// hostNames réunit les adresses qui désignent ce serveur depuis un conteneur.
func (r *Reader) hostNames(ctx context.Context, addr string) []string {
	out := []string{"host.docker.internal"}
	if addr != "" {
		out = append(out, addr)
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return out
	}
	for _, n := range networks.Items {
		// La passerelle d'un réseau de Swarm ne mène pas au serveur.
		if n.Driver != "bridge" {
			continue
		}
		for _, c := range n.IPAM.Config {
			if c.Gateway.IsValid() {
				out = append(out, c.Gateway.String())
			}
		}
	}
	return out
}

func (r *Reader) readNPM(ctx context.Context, id string) ([]core.Route, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var out []core.Route
	for _, folder := range npm.Folders {
		res, err := r.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: folder})
		if errdefs.IsNotFound(err) {
			continue // pas encore de redirection
		}
		if err != nil {
			return nil, err
		}
		routes, err := npm.Parse(io.LimitReader(res.Content, npm.Limit))
		res.Content.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, routes...)
	}
	return out, nil
}
