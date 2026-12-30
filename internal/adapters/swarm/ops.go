package swarm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelImage    = "com.docker.stack.image" // posée aussi par « docker stack deploy »
	labelManaged  = "nexora.managed"         // ressource créée depuis Nexora
	labelReplicas = "nexora.replicas"        // répliques à remettre au démarrage
	maxReplicas   = 500
)

var (
	_ core.Operator = (*Reader)(nil)

	validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

	errOwn = core.Refusal("Ce service ou ce réseau fait marcher Nexora et ne se modifie pas ici.")
)

func isOwn(name string, labels map[string]string) bool {
	return labels[labelStack] == ownStack || strings.HasPrefix(name, ownStack+"_")
}

// ChangeNetwork crée le réseau si besoin, puis y ajoute et en retire des
// services. Un service Swarm est relancé, un conteneur Compose ne l'est pas.
func (r *Reader) ChangeNetwork(ctx context.Context, o core.NetworkOrder) (core.NetworkChange, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	out := core.NetworkChange{Network: o.Network, Done: []string{}, Failed: []core.ServiceFault{}, Pending: []string{}}
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return out, err
	}
	if o.Create != "" {
		if out.Network, err = r.createNetwork(ctx, o); err != nil {
			return out, err
		}
	}
	res, err := r.docker.NetworkInspect(ctx, out.Network, client.NetworkInspectOptions{})
	if errdefs.IsNotFound(err) {
		return out, core.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	net := res.Network.Network
	if net.Ingress || isOwn(net.Name, net.Labels) {
		return out, errOwn
	}
	if err := r.checkMembers(ctx, net, o.Add, composed); err != nil {
		r.dropNew(ctx, o, net.ID)
		return out, err
	}
	try := func(id string, change func() error) {
		if err := change(); err != nil {
			slog.Error("changer un service de réseau", "service", id, "réseau", net.Name, "erreur", err)
			out.Failed = append(out.Failed, core.ServiceFault{Service: id, Reason: err.Error()})
			return
		}
		out.Done = append(out.Done, id)
	}
	for _, m := range o.Add {
		try(m.Service, func() error {
			if list := composed[m.Service]; list != nil {
				err := r.connect(ctx, net, list, m.Names)
				if err == nil {
					r.rememberNetwork(list, net.Name, m.Names, true)
				}
				return err
			}
			return r.update(ctx, m.Service, func(s *swarm.Service) (bool, error) {
				if slices.Contains(serviceNetworks(*s), net.ID) {
					return false, nil
				}
				t := &s.Spec.TaskTemplate
				t.Networks = append(t.Networks, swarm.NetworkAttachmentConfig{Target: net.ID, Aliases: m.Names})
				r.soften(ctx, s, slices.Contains(o.Overlap, m.Service))
				return true, nil
			})
		})
	}
	for _, id := range o.Remove {
		try(id, func() error {
			if list := composed[id]; list != nil {
				err := r.disconnect(ctx, net, list)
				if err == nil {
					r.rememberNetwork(list, net.Name, nil, false)
				}
				return err
			}
			return r.update(ctx, id, func(s *swarm.Service) (bool, error) {
				t := &s.Spec.TaskTemplate
				before := len(t.Networks)
				t.Networks = slices.DeleteFunc(t.Networks, func(n swarm.NetworkAttachmentConfig) bool { return n.Target == net.ID || n.Target == net.Name })
				if len(t.Networks) == before {
					r.forgetJoin(ctx, s.Spec, net)
					return false, nil
				}
				r.soften(ctx, s, slices.Contains(o.Overlap, id))
				return true, nil
			})
		})
	}
	if len(out.Done) == 0 && len(o.Add) > 0 && r.dropNew(ctx, o, net.ID) {
		return out, core.Refusal("Docker a refusé de relier ces services. Le réseau n'a pas été créé.")
	}
	return out, nil
}

// dropNew retire un réseau que l'opération vient de créer pour rien.
func (r *Reader) dropNew(ctx context.Context, o core.NetworkOrder, id string) bool {
	if o.Create == "" {
		return false
	}
	_, err := r.docker.NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	return err == nil
}

func (r *Reader) createNetwork(ctx context.Context, o core.NetworkOrder) (string, error) {
	if !validName.MatchString(o.Create) || strings.HasPrefix(o.Create, ownStack+"_") {
		return "", core.Refusal("Le nom d'un réseau contient des lettres sans accent, des chiffres, des tirets et des points, 63 au plus.")
	}
	all, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return "", err
	}
	// Docker accepte deux réseaux du même nom, ce qui les rend impossibles à distinguer.
	for _, n := range all.Items {
		if n.Name == o.Create {
			return "", core.Refusal("Un réseau porte déjà ce nom.")
		}
	}
	opts := client.NetworkCreateOptions{Driver: "overlay", Attachable: o.Attachable, Internal: o.Internal, Labels: map[string]string{labelManaged: "1"}}
	if o.Local {
		opts.Driver, opts.Attachable = "bridge", false
	}
	res, err := r.docker.NetworkCreate(ctx, o.Create, opts)
	if err != nil {
		return "", fmt.Errorf("créer le réseau : %w", err)
	}
	return res.ID, nil
}

// checkMembers refuse ce que Docker accepterait mais qui ne marcherait pas.
func (r *Reader) checkMembers(ctx context.Context, net network.Network, add []core.Member, composed map[string][]container.Summary) error {
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil && net.Scope == "swarm" {
		// Un serveur qui ne dirige pas le Swarm ne connaît que ses conteneurs.
		services.Items = nil
	}
	taken := map[string]string{}
	for _, s := range services.Items {
		for _, n := range s.Spec.TaskTemplate.Networks {
			if n.Target == net.ID {
				for _, name := range append([]string{s.Spec.Name}, n.Aliases...) {
					taken[name] = s.ID
				}
			}
		}
	}
	for id, list := range composed {
		for _, c := range list {
			for _, e := range c.NetworkSettings.Networks {
				if e != nil && e.NetworkID == net.ID {
					taken[c.Labels[labelComposed]] = id
				}
			}
		}
	}
	for _, m := range add {
		if list := composed[m.Service]; list != nil {
			for _, c := range list {
				if why := closedMode(c.HostConfig.NetworkMode); why != "" {
					return core.Refusal(c.Labels[labelComposed] + " ne peut rejoindre aucun réseau. " + why)
				}
			}
			if net.Scope == "swarm" && !net.Attachable {
				return core.Refusal("Ce réseau n'accepte que des services Swarm. Créez-en un nouveau pour y relier un service Compose.")
			}
		} else {
			i := slices.IndexFunc(services.Items, func(s swarm.Service) bool { return s.ID == m.Service })
			if i < 0 {
				return core.ErrNotFound
			}
			if isOwn(services.Items[i].Spec.Name, services.Items[i].Spec.Labels) {
				return errOwn
			}
			if net.Scope != "swarm" {
				return core.Refusal("Un service Swarm ne peut pas rejoindre un réseau local. Créez-en un nouveau.")
			}
		}
		for _, name := range m.Names {
			if !validName.MatchString(name) {
				return core.Refusal("Un des noms demandés n'est pas valable sur un réseau.")
			}
			if other := taken[name]; other != "" && other != m.Service {
				return core.Refusal("Le nom « " + name + " » désigne déjà un autre service sur ce réseau. Créez-en un nouveau.")
			}
			taken[name] = m.Service
		}
	}
	return nil
}

func (r *Reader) composeContainers(ctx context.Context) (map[string][]container.Summary, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	out := map[string][]container.Summary{}
	for _, c := range list.Items {
		if id := composeID(info.Info.Swarm.NodeID, c.Labels); id != "" {
			out[id] = append(out[id], c)
		}
	}
	return out, nil
}

// on dit si un conteneur est dans un réseau. Arrêté, il ne le désigne que par
// son nom : Docker ne note l'identifiant qu'au démarrage.
func on(c container.Summary, net network.Network) bool {
	if c.NetworkSettings == nil {
		return false
	}
	for name, e := range c.NetworkSettings.Networks {
		if e != nil && (e.NetworkID == net.ID || (e.NetworkID == "" && name == net.Name)) {
			return true
		}
	}
	return false
}

// closedMode explique pourquoi un conteneur ne peut rejoindre aucun réseau.
func closedMode(mode string) string {
	switch m := container.NetworkMode(mode); {
	case m.IsHost():
		return "Il utilise directement le réseau du serveur (network_mode: host)."
	case m.IsNone():
		return "Il est coupé de tout réseau (network_mode: none)."
	case m.IsContainer():
		return "Il partage le réseau d'un autre conteneur (network_mode)."
	}
	return ""
}

func (r *Reader) connect(ctx context.Context, net network.Network, list []container.Summary, names []string) error {
	began := time.Now()
	for _, c := range list {
		if on(c, net) {
			continue
		}
		aliases := slices.Compact(slices.Sorted(slices.Values(append([]string{c.Labels[labelComposed]}, names...))))
		// Docker retient tel quel ce qu'on donne à un conteneur arrêté : avec un
		// identifiant, ni Docker ni Nexora ne reconnaîtraient ensuite le réseau.
		target := net.ID
		if c.State != container.StateRunning {
			target = net.Name
		}
		// Swarm met parfois du temps à ouvrir un réseau à un conteneur, et Docker
		// abandonne ou répond que le réseau n'existe pas. Un nouvel essai suffit.
		var first error // la plus parlante : les suivantes disent seulement « not found »
		for try := 1; ; try++ {
			_, err := r.docker.NetworkConnect(ctx, target, client.NetworkConnectOptions{Container: c.ID, EndpointConfig: &network.EndpointSettings{Aliases: aliases}})
			if err == nil {
				break
			}
			if there, _ := r.attached(ctx, c.ID, net); there {
				break
			}
			if first == nil {
				first = errors.New(strings.TrimPrefix(err.Error(), "Error response from daemon: "))
			}
			if net.Scope != "swarm" || try == 4 || time.Since(began) > 30*time.Second || ctx.Err() != nil {
				return first
			}
			slog.Warn("nouvel essai pour relier un conteneur", "conteneur", c.ID, "réseau", net.Name, "erreur", err)
			time.Sleep(time.Duration(try) * time.Second)
		}
	}
	return nil
}

// attached relit l'état d'un conteneur. Il n'est dans le réseau, s'il tourne,
// qu'une fois son adresse reçue.
func (r *Reader) attached(ctx context.Context, id string, net network.Network) (bool, error) {
	res, err := r.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return false, err
	}
	c := res.Container
	if c.NetworkSettings == nil || c.State == nil {
		return false, nil
	}
	for name, e := range c.NetworkSettings.Networks {
		if e != nil && (e.NetworkID == net.ID || (e.NetworkID == "" && name == net.Name)) {
			return !c.State.Running || e.IPAddress.IsValid() || e.GlobalIPv6Address.IsValid(), nil
		}
	}
	return false, nil
}

func (r *Reader) disconnect(ctx context.Context, net network.Network, list []container.Summary) error {
	for _, c := range list {
		if !on(c, net) {
			continue
		}
		if _, err := r.docker.NetworkDisconnect(ctx, net.ID, client.NetworkDisconnectOptions{Container: c.ID}); err != nil {
			return err
		}
	}
	return nil
}

// Attachment regarde les conteneurs et les tâches eux-mêmes : une demande
// acceptée par Docker peut encore échouer, ou être annulée par Swarm.
func (r *Reader) Attachment(ctx context.Context, id, service string, in bool) (core.Attachment, error) {
	done, pending := core.Attachment{State: core.AttachmentDone}, core.Attachment{State: core.AttachmentPending}
	failed := func(why string) (core.Attachment, error) {
		return core.Attachment{State: core.AttachmentFailed, Reason: why}, nil
	}
	res, err := r.docker.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if errdefs.IsNotFound(err) {
		return failed("Le réseau n'existe plus.")
	}
	if err != nil {
		return pending, err
	}
	net := res.Network.Network
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return pending, err
	}
	if list := composed[service]; list != nil {
		for _, c := range list {
			there, err := r.attached(ctx, c.ID, net)
			if err != nil {
				return pending, err
			}
			if there != in {
				return failed("Docker a accepté la demande, mais le conteneur n'a pas changé de réseau.")
			}
		}
		return done, nil
	}
	got, err := r.docker.ServiceInspect(ctx, service, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return failed("Ce service n'existe plus.")
	}
	if err != nil {
		return pending, err
	}
	tasks, err := r.docker.TaskList(ctx, client.TaskListOptions{Filters: client.Filters{}.Add("service", service)})
	if err != nil {
		return pending, err
	}
	return attachment(got.Service, tasks.Items, id, in), nil
}

func attachment(s swarm.Service, tasks []swarm.Task, net string, in bool) core.Attachment {
	why := lastFailure(tasks)
	if slices.Contains(serviceNetworks(s), net) != in {
		return core.Attachment{State: core.AttachmentFailed, Reason: undone(s, why)}
	}
	if u := s.UpdateStatus; u != nil {
		switch u.State {
		case swarm.UpdateStatePaused, swarm.UpdateStateRollbackPaused, swarm.UpdateStateRollbackStarted, swarm.UpdateStateRollbackCompleted:
			return core.Attachment{State: core.AttachmentFailed, Reason: undone(s, why)}
		case swarm.UpdateStateUpdating:
			return core.Attachment{State: core.AttachmentPending, Reason: why}
		}
	}
	for _, t := range tasks {
		if t.DesiredState != swarm.TaskStateRunning {
			continue
		}
		there := slices.ContainsFunc(t.NetworksAttachments, func(a swarm.NetworkAttachment) bool { return a.Network.ID == net })
		if t.Status.State != swarm.TaskStateRunning || there != in {
			return core.Attachment{State: core.AttachmentPending, Reason: why}
		}
	}
	return core.Attachment{State: core.AttachmentDone}
}

// undone raconte une mise à jour que Swarm n'a pas menée au bout. Vide s'il n'y
// a rien à en dire.
func undone(s swarm.Service, why string) string {
	text := "Le changement a été annulé hors de Nexora."
	if u := s.UpdateStatus; u != nil {
		switch u.State {
		case swarm.UpdateStateRollbackStarted, swarm.UpdateStateRollbackCompleted:
			text = "La nouvelle copie n'a pas tenu : Swarm est revenu à la version précédente."
		case swarm.UpdateStatePaused, swarm.UpdateStateRollbackPaused:
			text = "La nouvelle copie n'a pas tenu : Swarm a suspendu la mise à jour."
		}
	}
	if why != "" {
		text += " Raison donnée par Docker : " + why
	}
	return text
}

func lastFailure(tasks []swarm.Task) string {
	var last swarm.Task
	for _, t := range tasks {
		if t.Status.Err != "" && t.Status.Timestamp.After(last.Status.Timestamp) {
			last = t
		}
	}
	return last.Status.Err
}

// update relit le service, applique change et recommence si quelqu'un d'autre
// l'a modifié entre-temps.
func (r *Reader) update(ctx context.Context, id string, change func(*swarm.Service) (bool, error)) error {
	for try := 0; ; try++ {
		res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
		if errdefs.IsNotFound(err) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		s := res.Service
		if isOwn(s.Spec.Name, s.Spec.Labels) {
			return errOwn
		}
		before := cloneSpec(s.Spec)
		changed, err := change(&s)
		if err != nil || !changed {
			return err
		}
		if err := r.rest(ctx, &s); err != nil {
			return err
		}
		// Une nouvelle image doit être cherchée dans son registre.
		look := imageOf(before) != imageOf(s.Spec)
		_, err = r.docker.ServiceUpdate(ctx, id, client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, RegistryAuthFrom: swarm.RegistryAuthFromSpec, QueryRegistry: look})
		if err == nil {
			r.remember(ctx, before, s.Spec)
		}
		if err == nil || try == 3 || !strings.Contains(err.Error(), "out of sequence") {
			return err
		}
	}
}

func imageOf(s swarm.ServiceSpec) string {
	if s.TaskTemplate.ContainerSpec == nil {
		return ""
	}
	return s.TaskTemplate.ContainerSpec.Image
}

// DeleteNetwork supprime un réseau que plus personne n'utilise.
func (r *Reader) DeleteNetwork(ctx context.Context, id string) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	res, err := r.docker.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	net := res.Network.Network
	if net.Ingress || isOwn(net.Name, net.Labels) || slices.Contains([]string{"bridge", "host", "none", "docker_gwbridge"}, net.Name) {
		return core.Refusal("Docker ou Nexora a besoin de ce réseau.")
	}
	_, err = r.docker.NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	if err != nil && (errdefs.IsConflict(err) || errdefs.IsPermissionDenied(err) || errdefs.IsFailedPrecondition(err) || strings.Contains(err.Error(), "in use") || strings.Contains(err.Error(), "active endpoints")) {
		return core.Refusal("Ce réseau est encore utilisé. Retirez d'abord ses services.")
	}
	return err
}

// RunService exécute une action simple sur un service.
func (r *Reader) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return err
	}
	if list := composed[id]; list != nil {
		if err := r.runCompose(ctx, list, o); err != nil || o.Action != core.ActionRemove {
			return err
		}
		l := list[0].Labels
		name := l[labelProject] + "_" + l[labelComposed]
		if err := r.dropLocals(ctx, func(x core.Local) bool { return x.Service == name }, false); err != nil || !o.Purge {
			return err
		}
		return r.purge(ctx, record{Name: name, Compose: true})
	}
	switch o.Action {
	case core.ActionRestart:
		return r.update(ctx, id, func(s *swarm.Service) (bool, error) {
			s.Spec.TaskTemplate.ForceUpdate++
			r.soften(ctx, s, o.Overlap)
			return true, nil
		})
	case core.ActionScale:
		return r.update(ctx, id, func(s *swarm.Service) (bool, error) { return scale(s, o.Replicas) })
	case core.ActionStop:
		return r.update(ctx, id, func(s *swarm.Service) (bool, error) { return scale(s, 0) })
	case core.ActionStart:
		return r.update(ctx, id, func(s *swarm.Service) (bool, error) {
			n, err := strconv.Atoi(s.Spec.Labels[labelReplicas])
			if err != nil || n < 1 {
				n = 1
			}
			return scale(s, n)
		})
	case core.ActionRollback:
		return r.rollback(ctx, id, o.Overlap)
	case core.ActionRemove:
		// update contrôle que le service existe et n'appartient pas à Nexora.
		var last swarm.ServiceSpec
		if err := r.update(ctx, id, func(s *swarm.Service) (bool, error) { last = s.Spec; return false, nil }); err != nil {
			return err
		}
		r.remember(ctx, last, last) // de quoi le recréer
		if _, err := r.docker.ServiceRemove(ctx, id, client.ServiceRemoveOptions{}); err != nil {
			return err
		}
		if err := r.dropLocals(ctx, func(l core.Local) bool { return l.Service == last.Name }, false); err != nil || !o.Purge {
			return err
		}
		return r.purge(ctx, record{Name: last.Name, Stack: last.Labels[labelStack]})
	}
	return core.Refusal("Action inconnue.")
}

func (r *Reader) purge(ctx context.Context, c record) error {
	if err := r.memory.purge(ctx, c); err != nil {
		slog.Error("effacer la configuration d'un service", "service", c.Name, "erreur", err)
		return core.Refusal("Le service est supprimé, mais sa configuration est restée sur le serveur : " + err.Error())
	}
	return nil
}

func (r *Reader) CreateVolume(ctx context.Context, o core.VolumeOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	if isOwn(o.Name, nil) {
		return core.Refusal("Les noms qui commencent par nexora_ sont réservés.")
	}
	// Docker rendrait un volume existant sans rien dire.
	_, err := r.docker.VolumeInspect(ctx, o.Name, client.VolumeInspectOptions{})
	if err == nil {
		return core.Refusal("Un volume porte déjà ce nom.")
	}
	if !errdefs.IsNotFound(err) {
		return err
	}
	_, err = r.docker.VolumeCreate(ctx, client.VolumeCreateOptions{Name: o.Name})
	return err
}

// DropVolume attend que Docker ait retiré les conteneurs du service supprimé :
// tant qu'il en reste un, même arrêté, il refuse de supprimer le volume.
func (r *Reader) DropVolume(ctx context.Context, name string) error {
	v, err := r.docker.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if isOwn(v.Volume.Name, v.Volume.Labels) {
		return errOwn
	}
	for end := time.Now().Add(45 * time.Second); ; {
		_, err := r.docker.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
		if err == nil || errdefs.IsNotFound(err) {
			return nil
		}
		if !errdefs.IsConflict(err) {
			return err
		}
		if time.Now().After(end) {
			return core.Refusal("Un conteneur l'utilise encore.")
		}
		time.Sleep(time.Second)
	}
}

// scale change le nombre de répliques. À zéro, il retient l'ancien nombre dans
// une étiquette pour que « Démarrer » le retrouve.
func scale(s *swarm.Service, n int) (bool, error) {
	m := s.Spec.Mode.Replicated
	if m == nil {
		return false, core.Refusal("Le nombre de répliques de ce service dépend du nombre de serveurs.")
	}
	if n < 0 || n > maxReplicas {
		return false, core.Refusal("Le nombre de répliques va de 0 à 500.")
	}
	now := uint64(1)
	if m.Replicas != nil {
		now = *m.Replicas
	}
	if now == uint64(n) {
		return false, nil
	}
	labels := maps.Clone(s.Spec.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	delete(labels, labelReplicas)
	if n == 0 {
		labels[labelReplicas] = strconv.FormatUint(now, 10)
	}
	to := uint64(n)
	s.Spec.Labels, m.Replicas = labels, &to
	return true, nil
}

func (r *Reader) rollback(ctx context.Context, id string, overlap bool) error {
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	s := res.Service
	if isOwn(s.Spec.Name, s.Spec.Labels) {
		return errOwn
	}
	if s.PreviousSpec == nil {
		return core.Refusal("Swarm ne garde aucune version précédente de ce service.")
	}
	// Swarm accepterait un retour vers un secret ou un réseau disparu, puis le
	// service resterait bloqué.
	if missing, err := r.missing(ctx, *s.PreviousSpec); err != nil || missing {
		if err != nil {
			return err
		}
		return core.Refusal("La version précédente utilise un secret, un fichier ou un réseau qui n'existe plus.")
	}
	// Le retour de Swarm suivrait l'ordre de relance de l'ancienne version, qui
	// peut couper le service. Une mise à jour ordinaire donne le même résultat.
	before := s.Spec
	s.Spec = *s.PreviousSpec
	r.soften(ctx, &s, overlap)
	_, err = r.docker.ServiceUpdate(ctx, id, client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, RegistryAuthFrom: swarm.RegistryAuthFromPreviousSpec})
	if err == nil {
		r.remember(ctx, before, s.Spec)
	}
	return err
}

func (r *Reader) missing(ctx context.Context, spec swarm.ServiceSpec) (bool, error) {
	secrets, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return false, err
	}
	configs, err := r.docker.ConfigList(ctx, client.ConfigListOptions{})
	if err != nil {
		return false, err
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return false, err
	}
	known := map[string]bool{}
	for _, x := range secrets.Items {
		known[x.ID] = true
	}
	for _, x := range configs.Items {
		known[x.ID] = true
	}
	for _, x := range networks.Items {
		known[x.ID], known[x.Name] = true, true
	}
	if c := spec.TaskTemplate.ContainerSpec; c != nil {
		for _, x := range c.Secrets {
			if !known[x.SecretID] {
				return true, nil
			}
		}
		for _, x := range c.Configs {
			if !known[x.ConfigID] {
				return true, nil
			}
		}
	}
	return slices.ContainsFunc(spec.TaskTemplate.Networks, func(n swarm.NetworkAttachmentConfig) bool { return !known[n.Target] }), nil
}

func (r *Reader) runCompose(ctx context.Context, list []container.Summary, o core.ServiceOrder) error {
	for _, c := range list {
		var err error
		switch o.Action {
		case core.ActionRestart:
			_, err = r.docker.ContainerRestart(ctx, c.ID, client.ContainerRestartOptions{})
		case core.ActionStop:
			_, err = r.docker.ContainerStop(ctx, c.ID, client.ContainerStopOptions{})
		case core.ActionStart:
			_, err = r.docker.ContainerStart(ctx, c.ID, client.ContainerStartOptions{})
		case core.ActionRemove:
			// Les volumes restent, même sans nom.
			if _, err = r.docker.ContainerStop(ctx, c.ID, client.ContainerStopOptions{}); err == nil {
				_, err = r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
			}
		default:
			return core.Refusal("Cette action n'existe pas pour un service Compose.")
		}
		if err != nil {
			return err
		}
	}
	return nil
}
