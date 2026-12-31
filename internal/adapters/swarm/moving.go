package swarm

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/mirror"
	"github.com/LeoMa33/nexora/internal/sealing"
)

const (
	// parked arrête un service présent sur chaque serveur : aucun ne porte ce nom.
	parked      = "node.hostname==nexora-arret"
	sealService = ownStack + "_passation"
	sealWait    = time.Minute
	runWait     = 5 * time.Minute
)

// Blueprints décrit des services pour un autre orchestrateur, valeurs comprises.
func (r *Reader) Blueprints(ctx context.Context, ids []string) ([]core.Blueprint, error) {
	secrets, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return nil, err
	}
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return nil, err
	}
	bases := baseNames(secrets.Items)
	out := []core.Blueprint{}
	for _, id := range ids {
		if list := composed[id]; list != nil {
			b, err := r.composeBlueprint(ctx, id, list, bases)
			if err != nil {
				return nil, err
			}
			out = append(out, b)
			continue
		}
		res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
		if err != nil {
			return nil, core.Refusal("Un des services choisis n'existe plus.")
		}
		s := res.Service
		if isOwn(s.Spec.Name, s.Spec.Labels) {
			return nil, errOwn
		}
		b := r.blueprint(ctx, s.Spec, bases)
		b.ID = s.ID
		boxes := r.tasksOf(ctx, s.ID)
		r.keepFiles(ctx, &b, boxes)
		b.Loose = r.loose(ctx, boxes)
		if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
			b.User, b.Groups, b.Refused = r.account(ctx, boxes, c.User, c.Groups, b.Refused)
			for i, f := range b.Configs {
				res, err := r.docker.ConfigInspect(ctx, f.ID, client.ConfigInspectOptions{})
				if err != nil {
					return nil, fmt.Errorf("lire le fichier %s : %w", f.Name, err)
				}
				b.Configs[i].Data = res.Config.Spec.Data
			}
		}
		out = append(out, b)
	}
	return out, nil
}

func (r *Reader) composeBlueprint(ctx context.Context, id string, list []container.Summary, bases map[string]string) (core.Blueprint, error) {
	c, err := r.composedFrom(ctx, id, list)
	if err != nil {
		return core.Blueprint{}, err
	}
	hosts := c.spec.TaskTemplate.ContainerSpec.Hosts
	for i, h := range hosts {
		if name, ok := strings.CutPrefix(h, "host-gateway "); ok {
			hosts[i] = cmp.Or(r.gateway(ctx), "172.17.0.1") + " " + name
		}
	}
	if container.NetworkMode(c.list[0].HostConfig.NetworkMode).IsHost() {
		c.refused = append(c.refused, "il utilise directement le réseau du serveur (network_mode: host).")
	}
	b := r.blueprint(ctx, c.spec, bases)
	b.ID, b.Print, b.Restart, b.Published = id, c.sum, c.restart, c.ports
	b.Exposes = c.exposes
	b.Refused, b.Notes = append(c.refused, b.Refused...), append(c.notes, b.Notes...)
	b.Notes = slices.DeleteFunc(b.Notes, func(n string) bool { return strings.HasPrefix(n, "Traefik") })
	if c.running == 0 {
		b.Refused = append(b.Refused, "il est à l'arrêt dans Compose. Laissez-le de côté, ou démarrez-le d'abord.")
	}
	for _, l := range c.locals {
		b.Notes = append(b.Notes, fmt.Sprintf("Son port %d n'est joignable que depuis le serveur. Dans Kubernetes, il le sera par l'adresse de sa fiche.", l.Port))
	}
	boxes := []string{}
	for _, x := range c.list {
		boxes = append(boxes, x.ID)
	}
	s := c.spec.TaskTemplate.ContainerSpec
	b.User, b.Groups, b.Refused = r.account(ctx, boxes, s.User, s.Groups, b.Refused)
	r.keepFiles(ctx, &b, boxes)
	b.Loose = r.loose(ctx, boxes)
	return b, nil
}

// tasksOf rend les conteneurs en marche d'un service Swarm sur ce serveur.
func (r *Reader) tasksOf(ctx context.Context, id string) []string {
	out := []string{}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", labelService+"="+id)})
	if err != nil {
		return out
	}
	for _, c := range list.Items {
		out = append(out, c.ID)
	}
	return out
}

// keepFiles laisse à leur place les fichiers du serveur montés un par un. Un
// volume de Kubernetes est un dossier : il ne peut pas les remplacer.
func (r *Reader) keepFiles(ctx context.Context, b *core.Blueprint, boxes []string) {
	if len(boxes) == 0 {
		return
	}
	for i, m := range b.Mounts {
		if m.Type != string(mount.TypeBind) || m.Shared {
			continue
		}
		res, err := r.docker.ContainerStatPath(ctx, boxes[0], client.ContainerStatPathOptions{Path: m.Target})
		if err == nil && !res.Stat.Mode.IsDir() {
			b.Mounts[i].Shared = true
			b.Notes = core.AddOnce(b.Notes, "Le fichier "+m.Source+" sert des deux côtés : ce qu'il y écrit pendant l'essai, l'original le voit.")
		}
	}
}

// blueprint traduit une description Swarm. Elle peut venir d'un service en
// place ou d'un fichier Compose.
func (r *Reader) blueprint(ctx context.Context, spec swarm.ServiceSpec, bases map[string]string) core.Blueprint {
	d := draftOf(swarm.Service{Spec: spec}, bases)
	b := core.Blueprint{Name: spec.Name, Short: d.Name, Stack: d.Stack, Replicas: d.Replicas, StartFirst: d.StartFirst, Limits: d.Limits, Print: printOf(spec)}
	note := func(text string) { b.Notes = core.AddOnce(b.Notes, text) }
	refuse := func(text string) { b.Refused = append(b.Refused, text) }
	switch {
	case spec.Mode.Global != nil:
		b.Global, b.Replicas = true, 1
	case spec.Mode.Replicated == nil:
		refuse("c'est une tâche, pas un service qui reste en marche.")
	case b.Replicas == 0:
		// Il est arrêté : son nombre d'avant l'arrêt est le bon.
		n, _ := strconv.Atoi(spec.Labels[labelReplicas])
		b.Replicas = max(1, n)
		note("Il est arrêté dans Swarm. La copie prévoit " + strconv.Itoa(b.Replicas) + " réplique.")
	}
	if slices.ContainsFunc(r.Cuts(), func(x core.Cut) bool { return x.Name == spec.Name }) {
		note("Son accès à Internet est limité. La copie n'a pas cette limite : réglez-la sur sa fiche si vous la voulez aussi.")
	}
	t, c := spec.TaskTemplate, spec.TaskTemplate.ContainerSpec
	if c == nil {
		refuse("il ne lance pas de conteneur.")
		return b
	}
	b.Image, b.Entrypoint, b.Args, b.Env, b.Dir, b.Hostname = c.Image, c.Command, c.Args, slices.Clone(c.Env), c.Dir, c.Hostname
	b.User, b.Groups, b.Refused = numbers(c.User, c.Groups, b.Refused)
	b.TTY, b.Stdin, b.ReadOnly, b.Hosts = c.TTY, c.OpenStdin, c.ReadOnly, c.Hosts
	b.CapAdd, b.CapDrop = c.CapabilityAdd, c.CapabilityDrop
	b.NoNewPrivileges = c.Privileges != nil && c.Privileges.NoNewPrivileges
	if c.StopGracePeriod != nil {
		b.Grace = *c.StopGracePeriod
	}
	for _, e := range append(slices.Clone(b.Env), b.Hostname) {
		if strings.Contains(e, "{{") {
			name, _, _ := strings.Cut(e, "=")
			refuse("« " + name + " » utilise un modèle de Swarm (« {{ … }} »), que Kubernetes ne remplit pas.")
		}
	}
	check, info := c.Healthcheck, r.image(ctx, c.Image)
	if check == nil && info.health {
		if res, err := r.docker.ImageInspect(ctx, c.Image); err == nil && res.Config != nil && res.Config.Healthcheck != nil {
			h := res.Config.Healthcheck
			check = &container.HealthConfig{Test: h.Test, Interval: h.Interval, Timeout: h.Timeout, StartPeriod: h.StartPeriod, Retries: h.Retries}
		}
	}
	if check != nil && len(check.Test) > 1 && check.Test[0] != "NONE" {
		b.Health = &core.Health{Test: check.Test, Interval: cmp.Or(check.Interval, 30*time.Second), Timeout: cmp.Or(check.Timeout, 30*time.Second), StartPeriod: check.StartPeriod, Retries: cmp.Or(check.Retries, 3)}
	}
	b.Exposes = info.ports
	if t.Resources != nil && t.Resources.Reservations != nil {
		b.Reserved = core.Limits{CPUs: float64(t.Resources.Reservations.NanoCPUs) / 1e9, MemoryBytes: t.Resources.Reservations.MemoryBytes}
	}
	for _, p := range d.Ports {
		if p.Published > 0 {
			b.Published = append(b.Published, p)
		}
	}
	for _, m := range c.Mounts {
		x := core.BlueMount{Mount: core.Mount{Type: string(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}}
		switch m.Type {
		case mount.TypeVolume:
			if m.Source == "" {
				note("Le volume sans nom de " + m.Target + " repart vide : Swarm ne le garde pas non plus d'une relance à l'autre.")
				continue
			}
			if o := m.VolumeOptions; o != nil {
				x.Subpath = o.Subpath
				if o.DriverConfig != nil && o.DriverConfig.Name != "" && o.DriverConfig.Name != "local" {
					refuse("le volume " + m.Source + " est géré par une extension de Docker.")
				}
			}
		case mount.TypeBind:
			x.Shared = m.ReadOnly || systemPath(m.Source)
		case mount.TypeTmpfs:
			if m.TmpfsOptions != nil {
				x.Size = m.TmpfsOptions.SizeBytes
			}
		default:
			refuse("le volume de type « " + string(m.Type) + " » n'existe pas dans Kubernetes.")
			continue
		}
		b.Mounts = append(b.Mounts, x)
	}
	for i, f := range c.Secrets {
		x := core.BlueFile{ID: f.SecretID, Name: d.Secrets[i].Name, Path: d.Secrets[i].Path, Mode: 0o444}
		if f.File != nil {
			x.UID, x.Mode = f.File.UID, uint32(f.File.Mode.Perm())
		}
		b.Secrets = append(b.Secrets, x)
	}
	for i, f := range c.Configs {
		x := core.BlueFile{ID: f.ConfigID, Name: f.ConfigName, Path: d.Configs[i].Path, Mode: 0o444}
		if f.File != nil {
			x.UID, x.Mode = f.File.UID, uint32(f.File.Mode.Perm())
		}
		b.Configs = append(b.Configs, x)
	}
	for _, n := range t.Networks {
		if closedMode(n.Target) != "" {
			refuse("il utilise directement le réseau du serveur.")
		}
	}
	if p := t.RestartPolicy; p != nil && p.Condition != "" && p.Condition != swarm.RestartPolicyConditionAny {
		note("Sa règle de relance n'est pas reprise : Kubernetes le relance après chaque arrêt.")
	}
	if p := t.Placement; p != nil && slices.ContainsFunc(p.Constraints, func(x string) bool { return !strings.HasPrefix(x, "node.role") }) {
		note("Ses contraintes de placement ne sont pas reprises : le cluster n'a qu'un serveur.")
	}
	if len(c.Ulimits) > 0 {
		note("Ses limites système (ulimits) ne sont pas reprises : celles de Kubernetes s'appliquent.")
	}
	if len(c.Sysctls) > 0 {
		note("Ses réglages du noyau (sysctls) ne sont pas repris.")
	}
	if c.DNSConfig != nil && len(c.DNSConfig.Nameservers)+len(c.DNSConfig.Search) > 0 {
		note("Ses serveurs DNS ne sont pas repris : ceux du cluster s'appliquent.")
	}
	return b
}

// printOf change dès qu'un réglage qui compte change. Une simple relance ou un
// changement du nombre de répliques n'en est pas un.
func printOf(spec swarm.ServiceSpec) string {
	t := spec.TaskTemplate
	t.ForceUpdate = 0
	raw, _ := json.Marshal(t)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func systemPath(name string) bool {
	return strings.HasSuffix(name, ".sock") || slices.ContainsFunc([]string{"/proc", "/sys", "/dev", "/run", "/var/run", "/etc", "/lib/modules", "/var/lib/docker"}, func(p string) bool {
		return name == p || strings.HasPrefix(name, p+"/")
	}) || name == "/"
}

// numbers lit un compte donné par ses numéros. Kubernetes n'accepte rien d'autre.
func numbers(user string, groups, refused []string) (string, []int64, []string) {
	ids := []int64{}
	for _, g := range groups {
		if n, err := strconv.ParseInt(g, 10, 64); err == nil {
			ids = append(ids, n)
		}
	}
	for part := range strings.SplitSeq(user, ":") {
		if _, err := strconv.ParseUint(part, 10, 32); err != nil && user != "" {
			return "", ids, append(refused, "il tourne sous le compte « "+user+" ». Kubernetes demande son numéro, par exemple 1000:1000.")
		}
	}
	return user, ids, refused
}

// account cherche dans l'image en marche le numéro d'un compte donné par son nom.
func (r *Reader) account(ctx context.Context, boxes []string, user string, groups, refused []string) (string, []int64, []string) {
	named := func(s string) bool { _, err := strconv.ParseUint(s, 10, 32); return s != "" && err != nil }
	name, group, _ := strings.Cut(user, ":")
	if !named(name) && !named(group) && !slices.ContainsFunc(groups, named) {
		return numbers(user, groups, refused)
	}
	if len(boxes) == 0 {
		return numbers(user, groups, refused)
	}
	users, all := r.accounts(ctx, boxes[0], "/etc/passwd"), r.accounts(ctx, boxes[0], "/etc/group")
	if x := users[name]; named(name) && len(x) > 1 {
		name = x[0]
		group = cmp.Or(group, x[1])
	}
	if x := all[group]; named(group) && len(x) > 0 {
		group = x[0]
	}
	list2 := []string{}
	for _, g := range groups {
		if x := all[g]; named(g) && len(x) > 0 {
			g = x[0]
		}
		list2 = append(list2, g)
	}
	if user = name; group != "" {
		user += ":" + group
	}
	// Le premier passage a pu refuser ce compte faute de savoir le lire.
	refused = slices.DeleteFunc(refused, func(s string) bool { return strings.HasPrefix(s, "il tourne sous le compte") })
	return numbers(user, list2, refused)
}

// accounts lit /etc/passwd ou /etc/group : pour chaque nom, ses numéros.
func (r *Reader) accounts(ctx context.Context, id, file string) map[string][]string {
	out := map[string][]string{}
	res, err := r.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: file})
	if err != nil {
		return out
	}
	defer res.Content.Close()
	files := tar.NewReader(res.Content)
	if _, err := files.Next(); err != nil {
		return out
	}
	text, err := io.ReadAll(io.LimitReader(files, 1<<20))
	if err != nil {
		return out
	}
	for line := range strings.Lines(string(text)) {
		if x := strings.Split(strings.TrimSpace(line), ":"); len(x) > 3 {
			out[x[0]] = x[2:4]
		}
	}
	return out
}

// Reveal lit la valeur de secrets, par une tâche unique qui la chiffre pour cet
// agent seul. Rien n'est écrit en clair.
func (r *Reader) Reveal(ctx context.Context, ids []string) (map[string][]byte, error) {
	if len(ids) == 0 {
		return map[string][]byte{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, sealWait)
	defer cancel()
	key, err := sealing.NewKey()
	if err != nil {
		return nil, err
	}
	image, err := r.ownImage(ctx)
	if err != nil {
		return nil, err
	}
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}
	refs := []*swarm.SecretReference{}
	for i, id := range ids {
		res, err := r.docker.SecretInspect(ctx, id, client.SecretInspectOptions{})
		if err != nil {
			return nil, core.Refusal("Un secret a disparu de Swarm.")
		}
		refs = append(refs, &swarm.SecretReference{SecretID: id, SecretName: res.Secret.Spec.Name, File: &swarm.SecretReferenceFileTarget{Name: strconv.Itoa(i), UID: "0", GID: "0", Mode: 0o400}})
	}
	if err := r.dropNamed(ctx, sealService); err != nil {
		return nil, err
	}
	one, labels := uint64(1), map[string]string{labelStack: ownStack}
	made, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: sealService, Labels: labels},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{Image: image, Args: []string{"seal", key.Public()}, User: "0:0", ReadOnly: true, Labels: labels, Secrets: refs,
				CapabilityDrop: []string{"ALL"}, Privileges: &swarm.Privileges{NoNewPrivileges: true}},
			Placement:     &swarm.Placement{Constraints: []string{"node.id==" + info.Info.Swarm.NodeID}},
			RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionNone},
			LogDriver:     &swarm.Driver{Name: "json-file"},
		},
		Mode: swarm.ServiceMode{ReplicatedJob: &swarm.ReplicatedJob{MaxConcurrent: &one, TotalCompletions: &one}},
	}})
	if err != nil {
		return nil, fmt.Errorf("lire les secrets : %w", err)
	}
	defer func() {
		if err := r.dropNamed(context.WithoutCancel(ctx), sealService); err != nil {
			slog.Error("retirer la tâche qui lit les secrets", "erreur", err)
		}
	}()
	for {
		tasks, err := r.docker.TaskList(ctx, client.TaskListOptions{Filters: client.Filters{}.Add("service", made.ID)})
		if err != nil {
			return nil, err
		}
		if len(tasks.Items) > 0 {
			switch s := tasks.Items[0].Status; s.State {
			case swarm.TaskStateComplete:
				return r.unseal(ctx, made.ID, key, ids)
			case swarm.TaskStateFailed, swarm.TaskStateRejected:
				return nil, fmt.Errorf("lire les secrets : %s", cmp.Or(s.Err, "la tâche a échoué"))
			}
		}
		select {
		case <-ctx.Done():
			return nil, core.Refusal("Swarm n'a pas rendu les secrets à temps.")
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (r *Reader) unseal(ctx context.Context, service string, key sealing.Key, ids []string) (map[string][]byte, error) {
	logs, err := r.docker.ServiceLogs(ctx, service, client.ServiceLogsOptions{ShowStdout: true})
	if err != nil {
		return nil, err
	}
	defer logs.Close()
	var text bytes.Buffer
	if _, err := stdcopy.StdCopy(&text, io.Discard, logs); err != nil {
		return nil, err
	}
	values, err := key.Open(text.String())
	if err != nil {
		return nil, fmt.Errorf("lire les secrets : %w", err)
	}
	out := map[string][]byte{}
	for i, id := range ids {
		value, ok := values[strconv.Itoa(i)]
		if !ok {
			return nil, core.Refusal("Swarm n'a pas rendu tous les secrets.")
		}
		out[id] = value
	}
	return out, nil
}

func (r *Reader) dropNamed(ctx context.Context, name string) error {
	list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{Filters: client.Filters{}.Add("name", name)})
	if err != nil {
		return err
	}
	for _, s := range list.Items {
		if s.Spec.Name == name {
			_, err = r.docker.ServiceRemove(ctx, s.ID, client.ServiceRemoveOptions{})
		}
	}
	return err
}

// Park arrête un service et rend ses ports. Swarm garderait sinon ceux qu'il
// publie, même sans aucune réplique.
func (r *Reader) Park(ctx context.Context, id string) error {
	if list, err := r.composeList(ctx, id); err != nil {
		return err
	} else if list != nil {
		return r.parkCompose(ctx, list)
	}
	return r.update(ctx, id, func(s *swarm.Service) (bool, error) {
		if e := s.Spec.EndpointSpec; e != nil {
			e.Ports = slices.DeleteFunc(slices.Clone(e.Ports), func(p swarm.PortConfig) bool { return p.PublishedPort > 0 })
		}
		if s.Spec.Mode.Global != nil {
			p := s.Spec.TaskTemplate.Placement
			if p == nil {
				p = &swarm.Placement{}
				s.Spec.TaskTemplate.Placement = p
			}
			p.Constraints = core.AddOnce(p.Constraints, parked)
			return true, nil
		}
		_, err := scale(s, 0)
		return true, err
	})
}

// Unpark rend à un service ses répliques et ses ports.
func (r *Reader) Unpark(ctx context.Context, x core.MoveService) error {
	id, replicas, ports := x.From, x.Replicas, x.Published
	if list, err := r.composeList(ctx, id); err != nil {
		return err
	} else if list != nil {
		return r.unparkCompose(ctx, list, x.Restart)
	}
	return r.wake(ctx, id, replicas, ports)
}

func (r *Reader) wake(ctx context.Context, id string, replicas int, ports []core.DraftPort) error {
	return r.update(ctx, id, func(s *swarm.Service) (bool, error) {
		if len(ports) > 0 {
			if s.Spec.EndpointSpec == nil {
				s.Spec.EndpointSpec = &swarm.EndpointSpec{Mode: swarm.ResolutionModeVIP}
			}
			for _, p := range ports {
				x := swarm.PortConfig{Protocol: network.IPProtocol(p.Protocol), TargetPort: uint32(p.Target), PublishedPort: uint32(p.Published), PublishMode: swarm.PortConfigPublishMode(p.Mode)}
				if !slices.Contains(s.Spec.EndpointSpec.Ports, x) {
					s.Spec.EndpointSpec.Ports = append(s.Spec.EndpointSpec.Ports, x)
				}
			}
		}
		if s.Spec.Mode.Global != nil {
			if p := s.Spec.TaskTemplate.Placement; p != nil {
				if p.Constraints = slices.DeleteFunc(slices.Clone(p.Constraints), func(x string) bool { return x == parked }); len(p.Constraints) == 0 {
					p.Constraints = nil // la description redevient celle d'avant, au détail près
				}
			}
			return true, nil
		}
		_, err := scale(s, max(1, replicas))
		return true, err
	})
}

// Unchanged dit si un service est resté tel qu'il a été copié.
func (r *Reader) Unchanged(ctx context.Context, id, print string) bool {
	if list, err := r.composeList(ctx, id); err != nil {
		return false
	} else if list != nil {
		c, err := r.composedFrom(ctx, id, list)
		return err == nil && c.sum == print
	}
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	return err == nil && printOf(res.Service.Spec) == print
}

// Emptied attend que plus aucun conteneur de ces services ne tourne.
func (r *Reader) Emptied(ctx context.Context, ids []string) error {
	ctx, cancel := context.WithTimeout(ctx, runWait)
	defer cancel()
	for {
		busy := ""
		composed, err := r.composeContainers(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			for _, c := range composed[id] {
				if c.State == container.StateRunning || c.State == container.StateRestarting {
					busy = strings.TrimPrefix(c.Names[0], "/")
				}
			}
		}
		for _, id := range ids {
			list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", labelService+"="+id)})
			if err != nil {
				return err
			}
			if len(list.Items) > 0 {
				busy = list.Items[0].Labels["com.docker.swarm.service.name"]
			}
		}
		if busy == "" {
			return nil
		}
		if err := pause(ctx); err != nil {
			return core.Refusal(busy + " ne s'arrête pas.")
		}
	}
}

// Serving attend que chaque service ait au moins une réplique en marche.
func (r *Reader) Serving(ctx context.Context, ids []string) error {
	ctx, cancel := context.WithTimeout(ctx, runWait)
	defer cancel()
	for {
		list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{Status: true})
		if err != nil {
			return err
		}
		late, err := r.composeLate(ctx, ids)
		if err != nil {
			return err
		}
		for _, s := range list.Items {
			if slices.Contains(ids, s.ID) && (s.ServiceStatus == nil || s.ServiceStatus.RunningTasks == 0) {
				late = s.Spec.Name
			}
		}
		if late == "" {
			return nil
		}
		if err := pause(ctx); err != nil {
			return core.Refusal(late + " ne redémarre pas. Regardez sa fiche.")
		}
	}
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}

// Haul désigne ce qu'il faut recopier : un volume ou un dossier du serveur.
type Haul struct {
	Source string
	Folder bool
}

func (h Haul) mount(target string, readOnly bool) mount.Mount {
	m := mount.Mount{Type: mount.TypeVolume, Source: h.Source, Target: target, ReadOnly: readOnly, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}
	if h.Folder {
		m.Type, m.VolumeOptions = mount.TypeBind, nil
	}
	return m
}

// Weigh mesure ce qui va être copié.
func (r *Reader) Weigh(ctx context.Context, list []Haul) ([]mirror.Size, error) {
	out := []mirror.Size{}
	if len(list) == 0 {
		return out, nil
	}
	mounts := []mount.Mount{}
	for i, h := range list {
		if !h.Folder {
			// Docker créerait un volume absent au lieu de le signaler.
			if _, err := r.docker.VolumeInspect(ctx, h.Source, client.VolumeInspectOptions{}); err != nil {
				return nil, core.Refusal("Le volume " + h.Source + " n'est pas sur ce serveur.")
			}
		}
		mounts = append(mounts, h.mount(mirror.From+"/"+strconv.Itoa(i), true))
	}
	err := r.mirror(ctx, mounts, nil, []string{"measure", strconv.Itoa(len(list))}, func(line []byte) error { return json.Unmarshal(line, &out) })
	if err == nil && len(out) != len(list) {
		err = errors.New("mesure incomplète")
	}
	return out, err
}

// Carry recopie une source dans un dossier. Avec freeze, une seconde passe suit,
// services figés le temps de prendre leurs derniers changements.
func (r *Reader) Carry(ctx context.Context, from, to Haul, freeze bool, tell func(int)) error {
	copy := func() error {
		done := false
		err := r.mirror(ctx, []mount.Mount{from.mount(mirror.From, true), to.mount(mirror.To, false)},
			[]string{"DAC_OVERRIDE", "CHOWN", "FOWNER", "FSETID", "MKNOD", "SETFCAP"}, []string{"copy"}, func(line []byte) error {
				var e mirror.Event
				if err := json.Unmarshal(line, &e); err != nil {
					return err
				}
				if e.Error != "" {
					return core.Refusal("La copie de " + from.Source + " a échoué : " + e.Error)
				}
				done = done || e.Done
				tell(e.Percent)
				return nil
			})
		if err == nil && !done {
			err = errors.New("la copie s'est arrêtée avant la fin")
		}
		return err
	}
	if err := copy(); err != nil || !freeze || from.Folder {
		return err
	}
	thaw, err := r.freeze(ctx, from.Source)
	if err != nil {
		slog.Warn("figer un service", "volume", from.Source, "erreur", err)
	}
	defer thaw()
	timer := time.AfterFunc(freezeLimit, thaw)
	defer timer.Stop()
	return copy()
}

// mirror lance la commande du même nom dans un conteneur jetable. Son étiquette
// est celle des sauvegardes : un arrêt brutal est réparé de la même façon.
func (r *Reader) mirror(ctx context.Context, mounts []mount.Mount, caps, args []string, each func([]byte) error) error {
	image, err := r.ownImage(ctx)
	if err != nil {
		return err
	}
	pids := int64(200)
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: image, Cmd: append([]string{"mirror"}, args...), User: "0:0", AttachStdout: true, AttachStderr: true,
			Labels: map[string]string{labelStack: ownStack, labelRole: roleVault}},
		HostConfig: &container.HostConfig{
			Mounts: mounts, NetworkMode: "none", ReadonlyRootfs: true,
			CapDrop: []string{"ALL"}, CapAdd: append([]string{"DAC_READ_SEARCH"}, caps...), SecurityOpt: []string{"no-new-privileges"},
			LogConfig: container.LogConfig{Type: "none"},
			Resources: container.Resources{Memory: 256 << 20, PidsLimit: &pids, CPUShares: 128},
		},
	})
	if err != nil {
		return fmt.Errorf("préparer la copie : %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if _, err := r.docker.ContainerRemove(ctx, made.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Warn("retirer le conteneur de copie", "erreur", err)
		}
	}()
	link, err := r.docker.ContainerAttach(ctx, made.ID, client.ContainerAttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return err
	}
	defer link.Close()
	stop := context.AfterFunc(ctx, link.Close)
	defer stop()
	if _, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		return err
	}
	out, in := io.Pipe()
	defer out.Close()
	var problems strings.Builder
	go func() {
		_, err := stdcopy.StdCopy(in, &problems, link.Reader)
		in.CloseWithError(err)
	}()
	seen := false
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		seen = true
		if err := each(lines.Bytes()); err != nil {
			return err
		}
	}
	if err := cmp.Or(ctx.Err(), lines.Err()); err != nil {
		return err
	}
	if !seen {
		return fmt.Errorf("la copie n'a rien répondu (%.300s)", strings.TrimSpace(problems.String()))
	}
	return nil
}

// Sharers nomme les services et conteneurs, hors de la liste, qui utilisent un
// volume ou un dossier.
func (r *Reader) Sharers(ctx context.Context, h Haul, except []string) ([]string, error) {
	out := map[string]bool{}
	uses := func(kind mount.Type, source string) bool {
		return source == h.Source && (kind == mount.TypeBind) == h.Folder
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return nil, err
	}
	for _, s := range services.Items {
		if c := s.Spec.TaskTemplate.ContainerSpec; c != nil && !slices.Contains(except, s.ID) &&
			slices.ContainsFunc(c.Mounts, func(m mount.Mount) bool { return uses(m.Type, m.Source) }) {
			out[s.Spec.Name] = true
		}
	}
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	for _, c := range list.Items {
		if slices.Contains(except, composeID(info.Info.Swarm.NodeID, c.Labels)) {
			continue
		}
		if c.Labels[labelService] == "" && c.Labels[labelRole] != roleVault &&
			slices.ContainsFunc(c.Mounts, func(m container.MountPoint) bool { return uses(m.Type, cmp.Or(m.Name, m.Source)) }) {
			out[strings.TrimPrefix(strings.Join(c.Names, " "), "/")] = true
		}
	}
	return slices.Sorted(maps.Keys(out)), nil
}

// Pulled dit si une image vient d'un registre. Kubernetes n'a pas accès aux
// images construites sur ce serveur.
func (r *Reader) Pulled(ctx context.Context, image string) bool {
	res, err := r.docker.ImageInspect(ctx, image)
	return err != nil || fromRegistry(res.InspectResponse)
}

// OnlyPort rend le port d'un service qui n'en annonce qu'un, sinon zéro.
func (r *Reader) OnlyPort(ctx context.Context, id string) (int, error) {
	image := ""
	if composed, err := r.composeContainers(ctx); err != nil {
		return 0, err
	} else if list := composed[id]; list != nil {
		image = list[0].ImageID
	} else {
		res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
		if err != nil {
			return 0, err
		}
		image = imageOf(res.Service.Spec)
	}
	if ports := r.image(ctx, image).ports; len(ports) == 1 {
		return ports[0], nil
	}
	return 0, nil
}
