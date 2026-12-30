package swarm

import (
	"context"
	"errors"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Les relais ouverts à Kubernetes prennent un port libre dans cette plage.
const (
	relayFirst = 23000
	relayLast  = 23999
)

// AddDoor, AddPassage et DropPassage reviennent à Kubernetes.
var errKube = errors.New("cette demande revient à Kubernetes")

func (r *Reader) AddDoor(context.Context, core.DoorOrder) (core.KubeDoor, error) {
	return core.KubeDoor{}, errKube
}
func (r *Reader) AddPassage(context.Context, core.PassageSpec) error { return errKube }
func (r *Reader) DropPassage(context.Context, string) error          { return errKube }

// OpenRelay ouvre un service aux pods du serveur. Le port n'écoute que sur
// l'adresse du pont de Docker, qui existe avant tout conteneur et n'est pas
// joignable depuis Internet.
func (r *Reader) OpenRelay(ctx context.Context, o core.RelayOrder) (core.Relay, error) {
	out := core.Relay{}
	bridge, err := r.docker.NetworkInspect(ctx, "bridge", client.NetworkInspectOptions{})
	if err != nil {
		return out, core.Refusal("Le réseau « bridge » de Docker est introuvable sur ce serveur : le passage n'a pas d'adresse où s'ouvrir.")
	}
	for _, c := range bridge.Network.IPAM.Config {
		if c.Gateway.Is4() && c.Gateway.IsPrivate() {
			out.Address = c.Gateway.String()
		}
	}
	if out.Address == "" {
		return out, core.Refusal("Docker n'a pas d'adresse privée sur ce serveur : le passage n'a pas d'endroit où s'ouvrir.")
	}
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return out, err
	}
	if list := composed[o.Service]; list != nil {
		out.Compose, out.Service = true, list[0].Labels[labelProject]+"_"+list[0].Labels[labelComposed]
	} else {
		s, err := r.docker.ServiceInspect(ctx, o.Service, client.ServiceInspectOptions{})
		if err != nil {
			return out, err
		}
		out.Service = s.Service.Spec.Name
	}
	// Un même relais sert à tous les espaces de Kubernetes.
	open, err := r.relays(ctx)
	if err != nil {
		return out, err
	}
	for _, l := range open {
		if l.Kube && l.Service == out.Service && l.Compose == out.Compose && l.Target == o.Target {
			out.Port = l.Port
			return out, nil
		}
	}
	var refused error
	for port := relayFirst; port <= relayLast; port++ {
		order := core.LocalOrder{Service: o.Service, Target: o.Target, Port: port, At: out.Address}
		if refused = r.localFree(ctx, order); refused != nil {
			continue
		}
		out.Port, out.Fresh = port, true
		return out, r.OpenLocal(ctx, order)
	}
	return out, refused
}

// relays liste tous les relais, Swarm et Compose.
func (r *Reader) relays(ctx context.Context) ([]core.Local, error) {
	out := []core.Local{}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{Filters: client.Filters{}.Add("label", labelLocal)})
	if err != nil {
		return nil, err
	}
	for _, s := range services.Items {
		if l, ok := localOf(s.Spec.Labels); ok {
			out = append(out, l)
		}
	}
	var list []container.Summary
	if list, err = r.localContainers(ctx); err != nil {
		return nil, err
	}
	for _, c := range list {
		if l, ok := localOf(c.Labels); ok {
			l.Compose = true
			out = append(out, l)
		}
	}
	return out, nil
}
