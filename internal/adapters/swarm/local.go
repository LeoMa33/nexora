package swarm

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/gate"
)

const (
	labelLocal       = "nexora.local.port"
	labelLocalTarget = "nexora.local.target"
	labelLocalFor    = "nexora.local.service"
	labelLocalAt     = "nexora.local.at" // adresse, pour un relais ouvert à Kubernetes
	localPrefix      = ownStack + "_local_"
	localContainer   = "nexora-local-"
	localVolume      = ownStack + "_local"
	localBridge      = ownStack + "_passage"
	gateService      = ownStack + "_acces"
)

var _ core.LocalKeeper = (*Reader)(nil)

func localLabels(service string, o core.LocalOrder) map[string]string {
	out := map[string]string{
		labelStack: ownStack, labelLocalFor: service,
		labelLocal: strconv.Itoa(o.Port), labelLocalTarget: strconv.Itoa(o.Target),
	}
	if o.At != "" {
		out[labelLocalAt] = o.At
	}
	return out
}

func localOf(labels map[string]string) (core.Local, bool) {
	port, err := strconv.Atoi(labels[labelLocal])
	target, _ := strconv.Atoi(labels[labelLocalTarget])
	return core.Local{Port: port, Target: target, Service: labels[labelLocalFor], Kube: labels[labelLocalAt] != "", State: core.LocalStarting}, err == nil
}

// OpenLocal pose un relais dans un réseau du service. Pour Swarm, le relais
// passe par l'accès local de Nexora : Swarm ne sait pas ouvrir un port sur la
// seule adresse 127.0.0.1.
func (r *Reader) OpenLocal(ctx context.Context, o core.LocalOrder) error {
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return err
	}
	if err := r.localFree(ctx, o); err != nil {
		return err
	}
	if list := composed[o.Service]; list != nil {
		if o.Private {
			return core.Refusal("Le port public d'un service Compose se retire dans son fichier, ou se ferme avec le pare-feu.")
		}
		r.ops.Lock()
		defer r.ops.Unlock()
		return r.openComposeLocal(ctx, list, o)
	}

	d, err := r.Draft(ctx, o.Service)
	if err != nil {
		return err
	}
	name := d.FullName()
	net, err := r.localNetwork(ctx, d.Networks)
	if err != nil {
		return err
	}
	changed := false
	if o.Private {
		n := len(d.Ports)
		d.Ports = slices.DeleteFunc(d.Ports, func(p core.DraftPort) bool { return p.Target == o.Target && p.Protocol == "tcp" })
		changed = len(d.Ports) < n
	}
	if net == "" {
		// Sans réseau, personne ne peut joindre ce service de l'intérieur.
		own := name + "_local"
		found, err := r.docker.NetworkInspect(ctx, own, client.NetworkInspectOptions{})
		switch {
		case err == nil:
			d.Networks = append(d.Networks, found.Network.ID)
		case errdefs.IsNotFound(err):
			d.NewNetwork = own
		default:
			return err
		}
		changed, net = true, own
	}
	if changed {
		if err := r.UpdateService(ctx, o.Service, core.DraftOrder{Draft: d}); err != nil {
			return err
		}
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	return r.openSwarmLocal(ctx, name, net, o)
}

// localNetwork choisit un réseau du service où un relais peut entrer.
func (r *Reader) localNetwork(ctx context.Context, ids []string) (string, error) {
	list, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		for _, n := range list.Items {
			if n.ID != id {
				continue
			}
			if why := closedMode(n.Name); why != "" {
				return "", core.Refusal(why + " Son port est déjà joignable sur le serveur, sans relais.")
			}
			if n.Scope == "swarm" && !n.Ingress && n.Driver == "overlay" {
				return n.ID, nil
			}
		}
	}
	return "", nil
}

// localFree refuse un port que le serveur utilise déjà.
func (r *Reader) localFree(ctx context.Context, o core.LocalOrder) error {
	taken := func(by string) error {
		return core.Refusal(fmt.Sprintf("Le port %d du serveur est déjà pris par %s. Choisissez-en un autre.", o.Port, by))
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil && !errdefs.IsUnavailable(err) {
		return err
	}
	for _, s := range services.Items {
		if s.Spec.Name == gateService && s.Spec.TaskTemplate.ContainerSpec != nil {
			if slices.ContainsFunc(s.Spec.TaskTemplate.ContainerSpec.Args, func(a string) bool { return strings.HasSuffix(a, ":"+strconv.Itoa(o.Port)) }) {
				return taken("Nexora")
			}
		}
		if s.Spec.Labels[labelLocal] == strconv.Itoa(o.Port) {
			return taken("l'accès local de " + s.Spec.Labels[labelLocalFor])
		}
		for _, p := range s.Endpoint.Ports {
			freed := o.Private && s.ID == o.Service && int(p.TargetPort) == o.Target
			if int(p.PublishedPort) == o.Port && p.Protocol == network.TCP && !freed {
				return taken(s.Spec.Name)
			}
		}
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return err
	}
	for _, c := range list.Items {
		if c.Labels[labelService] != "" {
			continue // déjà vu avec les services
		}
		for _, p := range c.Ports {
			if int(p.PublicPort) == o.Port && p.Type == "tcp" {
				return taken(strings.TrimPrefix(c.Names[0], "/"))
			}
		}
	}
	return nil
}

func (r *Reader) openSwarmLocal(ctx context.Context, name, net string, o core.LocalOrder) error {
	list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list.Items, func(s swarm.Service) bool { return s.Spec.Name == gateService })
	if i < 0 || list.Items[i].Spec.TaskTemplate.ContainerSpec == nil {
		return core.Refusal("L'accès local de Nexora est introuvable. Relancez sa commande d'installation.")
	}
	door := list.Items[i].Spec
	if !slices.ContainsFunc(door.TaskTemplate.ContainerSpec.Mounts, func(m mount.Mount) bool { return m.Source == localVolume }) {
		return core.Refusal("L'accès local de Nexora date d'une version précédente. Relancez sa commande d'installation.")
	}
	// L'adresse de chaque réplique : le relais passe à la suivante si l'une se tait.
	target := joinPort("tasks."+name, o.Target)
	args := []string{"--dir=" + gate.LocalDir, "--port=" + strconv.Itoa(o.Port), "--target=" + target}
	if o.At != "" {
		args = append(args, "--at="+o.At)
	}
	labels, stop := localLabels(name, o), 3*time.Second
	one := uint64(1)
	delay := 3 * time.Second
	_, err = r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: localPrefix + strconv.Itoa(o.Port), Labels: labels},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{
				Image: door.TaskTemplate.ContainerSpec.Image, Args: append([]string{"relay"}, args...), User: "10001:10001", Labels: labels,
				ReadOnly: true, StopGracePeriod: &stop, CapabilityDrop: []string{"ALL"},
				Privileges:  &swarm.Privileges{NoNewPrivileges: true},
				Mounts:      []mount.Mount{{Type: mount.TypeVolume, Source: localVolume, Target: gate.LocalDir}},
				Healthcheck: localHealth(args),
			},
			Resources: &swarm.ResourceRequirements{Limits: &swarm.Limit{MemoryBytes: 64 << 20, Pids: 200}},
			// Le même serveur que l'accès local : ils partagent un dossier.
			Placement:     door.TaskTemplate.Placement,
			RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionAny, Delay: &delay},
			Networks:      []swarm.NetworkAttachmentConfig{{Target: net}},
			LogDriver:     &swarm.Driver{Name: "json-file", Options: map[string]string{"max-size": "1m", "max-file": "2"}},
		},
		Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &one}},
	}})
	return err
}

// localHealth ne fait jamais redémarrer le relais : une cible arrêtée n'est pas
// une panne du relais. Son dernier résultat sert à l'affichage.
func localHealth(args []string) *container.HealthConfig {
	return &container.HealthConfig{
		Test:     append([]string{"CMD", "/nexora", "relay-check"}, args...),
		Interval: 10 * time.Second, Timeout: 5 * time.Second, Retries: 1_000_000,
		StartPeriod: 30 * time.Second, StartInterval: 2 * time.Second,
	}
}

// openComposeLocal passe par un conteneur ordinaire : lui peut entrer dans le
// réseau d'un projet et n'ouvrir son port que sur 127.0.0.1.
func (r *Reader) openComposeLocal(ctx context.Context, list []container.Summary, o core.LocalOrder) error {
	c := slices.MinFunc(list, func(a, b container.Summary) int { return strings.Compare(a.Names[0], b.Names[0]) })
	if why := closedMode(c.HostConfig.NetworkMode); why != "" {
		return core.Refusal(why + " Un relais ne peut pas le joindre.")
	}
	labels := c.Labels
	service := labels[labelProject] + "_" + labels[labelComposed]
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	into := ""
	for _, n := range networks.Items {
		if n.Name != "bridge" && (n.Scope != "swarm" || n.Attachable) && slices.Contains(summaryNetworks(c), n.Name) {
			into = n.Name
			break
		}
	}
	if into == "" {
		return core.Refusal("Ce service n'a aucun réseau où un relais peut entrer. Reliez-le d'abord à un réseau.")
	}
	return r.runComposeLocal(ctx, service, into, strings.TrimPrefix(c.Names[0], "/"), o)
}

func (r *Reader) runComposeLocal(ctx context.Context, service, into, host string, o core.LocalOrder) error {
	image, err := r.ownImage(ctx)
	if err != nil {
		return err
	}
	if _, err := r.docker.NetworkInspect(ctx, localBridge, client.NetworkInspectOptions{}); errdefs.IsNotFound(err) {
		_, err = r.docker.NetworkCreate(ctx, localBridge, client.NetworkCreateOptions{
			Driver: "bridge", Labels: map[string]string{labelStack: ownStack},
			Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"}, // les relais ne se parlent pas
		})
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	address, err := netip.ParseAddr(cmp.Or(o.At, "127.0.0.1"))
	if err != nil {
		return err
	}
	labels := localLabels(service, o)
	labels[labelLocal+".network"], labels[labelLocal+".host"] = into, host
	port, err := network.ParsePort(strconv.Itoa(o.Port) + "/tcp")
	if err != nil {
		return err
	}
	args, pids := []string{"--port=" + strconv.Itoa(o.Port), "--target=" + joinPort(host, o.Target)}, int64(200)
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: localContainer + strconv.Itoa(o.Port),
		Config: &container.Config{
			Image: image, Cmd: append([]string{"relay"}, args...), User: "10001:10001", Labels: labels,
			ExposedPorts: network.PortSet{port: {}}, Healthcheck: localHealth(args),
		},
		HostConfig: &container.HostConfig{
			NetworkMode: localBridge, ReadonlyRootfs: true, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"},
			PortBindings:  network.PortMap{port: {{HostIP: address, HostPort: strconv.Itoa(o.Port)}}},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
			Resources:     container.Resources{Memory: 64 << 20, PidsLimit: &pids},
			LogConfig:     container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "2"}},
		},
	})
	if err != nil {
		return err
	}
	_, err = r.docker.NetworkConnect(ctx, into, client.NetworkConnectOptions{Container: made.ID})
	if err == nil {
		_, err = r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{})
	}
	if err != nil {
		if _, e := r.docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true}); e != nil {
			slog.Warn("retirer un relais", "erreur", e)
		}
		return core.Refusal("Docker n'a pas pu ouvrir cet accès : " + strings.TrimPrefix(err.Error(), "Error response from daemon: "))
	}
	return nil
}

func joinPort(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// CloseLocal retire un relais. Le service lui-même n'est pas touché.
func (r *Reader) CloseLocal(ctx context.Context, port int) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	return r.dropLocals(ctx, func(l core.Local) bool { return l.Port == port }, true)
}

func (r *Reader) dropLocals(ctx context.Context, match func(core.Local) bool, needed bool) error {
	found := false
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{Filters: client.Filters{}.Add("label", labelLocal)})
	if err != nil && needed {
		slog.Debug("lire les relais Swarm", "erreur", err) // un simple exécutant n'a que ses conteneurs
	}
	for _, s := range services.Items {
		if l, ok := localOf(s.Spec.Labels); ok && match(l) {
			found = true
			if _, err := r.docker.ServiceRemove(ctx, s.ID, client.ServiceRemoveOptions{}); err != nil {
				return err
			}
		}
	}
	list, err := r.localContainers(ctx)
	if err != nil {
		return err
	}
	for _, c := range list {
		if l, ok := localOf(c.Labels); ok && match(l) {
			found = true
			if _, err := r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
				return err
			}
		}
	}
	if needed && !found {
		return core.ErrNotFound
	}
	return nil
}

// localContainers liste les relais posés pour Compose, hors tâches Swarm.
func (r *Reader) localContainers(ctx context.Context) ([]container.Summary, error) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelLocal)})
	return slices.DeleteFunc(list.Items, func(c container.Summary) bool { return c.Labels[labelService] != "" }), err
}

// locals dit, pour chaque relais de ce serveur, s'il marche de bout en bout.
func (r *Reader) locals(ctx context.Context, node string, list []container.Summary) []core.Local {
	out := []core.Local{}
	for _, c := range list {
		l, ok := localOf(c.Labels)
		if !ok {
			continue
		}
		l.NodeID, l.Compose = node, c.Labels[labelService] == ""
		if l.Compose || c.State == container.StateRunning {
			res, err := r.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
			if err != nil {
				continue
			}
			l.State, l.Problem = localState(res.Container.State)
			out = append(out, l)
		}
	}
	return out
}

func localState(s *container.State) (state, problem string) {
	switch {
	case s == nil:
		return core.LocalStarting, ""
	case !s.Running:
		return core.LocalFailed, "Le relais est arrêté. " + s.Error
	case s.Health == nil || len(s.Health.Log) == 0:
		return core.LocalStarting, ""
	}
	last := s.Health.Log[len(s.Health.Log)-1]
	if last.ExitCode == 0 {
		return core.LocalOK, ""
	}
	return core.LocalFailed, strings.TrimPrefix(strings.TrimSpace(last.Output), "Erreur : ")
}

// renewLocals remet les relais de Compose sur l'image de cet agent, après une
// mise à jour de Nexora. L'installation s'occupe de ceux de Swarm.
func (r *Reader) renewLocals(ctx context.Context) {
	image, err := r.ownImage(ctx)
	if err != nil {
		slog.Warn("mettre à jour les accès locaux", "erreur", err)
		return
	}
	list, err := r.localContainers(ctx)
	if err != nil {
		slog.Warn("mettre à jour les accès locaux", "erreur", err)
	}
	for _, c := range list {
		l, ok := localOf(c.Labels)
		if !ok || c.ImageID == image {
			continue
		}
		if _, err = r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err == nil {
			err = r.runComposeLocal(ctx, l.Service, c.Labels[labelLocal+".network"], c.Labels[labelLocal+".host"], core.LocalOrder{Target: l.Target, Port: l.Port, At: c.Labels[labelLocalAt]})
		}
		if err != nil {
			slog.Error("remettre un accès local", "port", l.Port, "erreur", err)
		}
	}
}
