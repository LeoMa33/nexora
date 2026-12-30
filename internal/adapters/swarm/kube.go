package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/k3s"
)

// KubeSite dit si ce serveur peut accueillir Kubernetes.
func (r *Reader) KubeSite(ctx context.Context) (core.KubeSite, error) {
	a, err := r.k3s(ctx, "site")
	return a.Site, err
}

// k3s agit sur le serveur depuis un conteneur jetable, seul à en avoir le droit.
func (r *Reader) k3s(ctx context.Context, action string, ports ...core.KubePorts) (k3s.Answer, error) {
	var a k3s.Answer
	nets, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return a, err
	}
	o := k3s.Order{Used: []string{}}
	if len(ports) > 0 {
		o.Ports = ports[0]
	}
	for _, n := range nets.Items {
		for _, c := range n.IPAM.Config {
			if c.Subnet.IsValid() {
				o.Used = append(o.Used, c.Subnet.String())
			}
		}
	}
	if action == string(core.KubeInstall) {
		if o.Watch, err = r.published(ctx); err != nil {
			return a, err
		}
	}
	in, err := json.Marshal(o)
	if err != nil {
		return a, err
	}
	out, problems, code, err := r.job(ctx, job{args: []string{"k3s", action}, host: true, stdin: strings.NewReader(string(in)),
		mounts: []mount.Mount{{Type: mount.TypeBind, Source: "/", Target: k3s.Root}}})
	if err != nil {
		return a, err
	}
	if code != 0 {
		return a, core.Refusal("K3s : " + complaint(problems))
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return a, fmt.Errorf("lire la réponse de K3s : %w", err)
	}
	if a.Refused != "" {
		return a, core.Refusal(a.Refused)
	}
	return a, nil
}

// published liste les ports TCP que Docker ouvre sur ce serveur.
func (r *Reader) published(ctx context.Context) ([]int, error) {
	out := []int{}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	for _, c := range list.Items {
		for _, p := range c.Ports {
			if p.PublicPort > 0 && p.Type == "tcp" && !slices.Contains(out, int(p.PublicPort)) {
				out = append(out, int(p.PublicPort))
			}
		}
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return nil, err
	}
	for _, s := range services.Items {
		for _, p := range s.Endpoint.Ports {
			if p.PublishedPort > 0 && p.Protocol == network.TCP && !slices.Contains(out, int(p.PublishedPort)) {
				out = append(out, int(p.PublishedPort))
			}
		}
	}
	return out, nil
}

// TurnKube installe K3s, le met à jour, le retire ou s'y relie.
func (r *Reader) TurnKube(ctx context.Context, action core.KubeAction) (core.KubeAccess, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	if action == core.KubeInstall || action == core.KubeUpgrade {
		a, err := r.k3s(ctx, "site")
		if err != nil {
			return a.Access, err
		}
		if len(a.Site.Blocks) > 0 {
			return a.Access, core.Refusal(a.Site.Blocks[0])
		}
		if err := r.fetchK3s(ctx); err != nil {
			return a.Access, err
		}
	}
	if action == core.KubeInstall {
		// Avant le démarrage : l'API de Kubernetes n'est jamais ouverte à Internet.
		if err := r.guardKube(ctx, true); err != nil {
			return core.KubeAccess{}, err
		}
	}
	a, err := r.k3s(ctx, string(action))
	if (action == core.KubeInstall && err != nil) || (action == core.KubeRemove && err == nil) {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if gerr := r.guardKube(back, false); gerr != nil && err == nil {
			err = gerr
		}
	}
	return a.Access, err
}

// SetKubePorts laisse Kubernetes prendre des ports publics, ou les lui retire.
func (r *Reader) SetKubePorts(ctx context.Context, p core.KubePorts) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	_, err := r.k3s(ctx, string(core.KubeOpen), p)
	return err
}

func (r *Reader) fetchK3s(ctx context.Context) error {
	_, problems, code, err := r.job(ctx, job{args: []string{"k3s-fetch"}, network: "bridge",
		mounts: []mount.Mount{{Type: mount.TypeBind, Source: k3s.Bay, Target: k3s.Inside, BindOptions: &mount.BindOptions{CreateMountpoint: true}}}})
	if err == nil && code != 0 {
		err = core.Refusal("K3s n'a pas pu être téléchargé : " + complaint(problems))
	}
	return err
}

// complaint isole l'erreur d'un programme de Nexora de ses logs.
func complaint(text string) string {
	_, after, ok := strings.Cut(text, "Erreur : ")
	if !ok {
		after = lastLine(text)
	}
	return strings.Join(strings.Fields(after), " ")
}

// guardKube ferme à Internet les ports de Kubernetes, ou les oublie.
func (r *Reader) guardKube(ctx context.Context, closed bool) error {
	f, err := r.Firewall(ctx)
	if err != nil {
		return err
	}
	if !f.Active {
		if !closed {
			return nil
		}
		if err := r.turnFirewall(ctx, core.FirewallOn, core.FirewallOrder{}); err != nil {
			return fmt.Errorf("activer le pare-feu : %w", err)
		}
	}
	o := core.FirewallOrder{Closed: slices.DeleteFunc(slices.Clone(f.Closed), func(p core.PortRef) bool { return slices.Contains(k3s.Ports, p) })}
	if closed {
		o.Closed = append(o.Closed, k3s.Ports...)
	}
	if err := r.turnFirewall(ctx, core.FirewallSet, o); err != nil {
		return err
	}
	// Rien n'écoutait encore sur ces ports : aucun risque de vous couper l'accès.
	return r.turnFirewall(ctx, core.FirewallKeep, core.FirewallOrder{})
}
