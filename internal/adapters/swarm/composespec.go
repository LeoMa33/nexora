package swarm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelDepends  = "com.docker.compose.depends_on"
	usualShm      = 64 << 20 // taille de /dev/shm que Docker donne sans qu'on la demande
	composePrefix = "com.docker.compose."
)

// composeUnit est un service Compose décrit d'après ses conteneurs. Son fichier
// n'est pas nécessaire : Portainer garde le sien hors de portée.
type composeUnit struct {
	id, project, name string
	// spec le décrit pour Swarm, sans ses réseaux ni ses ports.
	spec    swarm.ServiceSpec
	list    []container.InspectResponse
	nets    []composeNet
	ports   []core.DraftPort // ouverts sur toutes les adresses
	locals  []core.MoveLocal // ouverts sur 127.0.0.1 seulement
	exposes []int
	restart string
	running int
	sick    bool // son contrôle de santé échoue déjà
	local   bool // son image n'existe que sur ce serveur
	notes   []string
	refused []string
	needs   []string // services à démarrer avant lui
	sum     string   // empreinte du service tel que Compose l'a lancé
}

// composeNet est un réseau du service, avec les noms qu'il y porte.
type composeNet struct {
	id, name string
	names    []string
	fixed    bool // une adresse a été choisie, ou donnée par Swarm
}

func (c composeUnit) full() string { return c.project + "_" + c.name }

// composedOf décrit chaque service demandé.
func (r *Reader) composedOf(ctx context.Context, ids []string) ([]composeUnit, error) {
	all, err := r.composeContainers(ctx)
	if err != nil {
		return nil, err
	}
	out := []composeUnit{}
	for _, id := range ids {
		if all[id] == nil {
			return nil, core.Refusal("Un des services choisis n'existe plus.")
		}
		c, err := r.composedFrom(ctx, id, all[id])
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (r *Reader) composedFrom(ctx context.Context, id string, list []container.Summary) (composeUnit, error) {
	found := []container.InspectResponse{}
	for _, x := range list {
		res, err := r.docker.ContainerInspect(ctx, x.ID, client.ContainerInspectOptions{})
		if err != nil {
			return composeUnit{}, fmt.Errorf("lire un conteneur : %w", err)
		}
		if res.Container.Config != nil && res.Container.HostConfig != nil && res.Container.State != nil {
			found = append(found, res.Container)
		}
	}
	if len(found) == 0 {
		return composeUnit{}, core.Refusal("Un des services choisis n'existe plus.")
	}
	last := newest(found)
	res, err := r.docker.ImageInspect(ctx, last.Image)
	if err != nil {
		return composeUnit{}, core.Refusal(last.Config.Labels[labelComposed] + " : l'image de son conteneur n'est plus sur ce serveur. Relancez d'abord ce projet.")
	}
	c := composedSpec(id, found, res.InspectResponse)
	ref, digest, known := pinned(last.Config.Image, res.InspectResponse)
	if known {
		c.spec.TaskTemplate.ContainerSpec.Image = ref + "@" + digest
	} else {
		c.local = true
		now, err := r.docker.ImageInspect(ctx, last.Config.Image)
		if err != nil || now.ID != last.Image {
			c.refused = append(c.refused, "son image "+last.Config.Image+" a été reconstruite ou retirée depuis son lancement. Relancez d'abord ce projet.")
		}
	}
	c.sum = c.print()
	for _, n := range c.nets {
		if !n.fixed {
			continue
		}
		// Sur un réseau de Swarm, c'est lui qui a donné l'adresse.
		if res, err := r.docker.NetworkInspect(ctx, n.name, client.NetworkInspectOptions{}); err == nil && res.Network.Scope != "swarm" {
			c.notes = append(c.notes, "Son adresse fixe sur le réseau "+n.name+" n'est pas reprise : les autres doivent le joindre par son nom.")
		}
	}
	return c, nil
}

// newest rend le conteneur le plus récent : après une mise à jour partielle, il
// fait foi.
func newest(list []container.InspectResponse) container.InspectResponse {
	return slices.MaxFunc(list, func(a, b container.InspectResponse) int {
		return cmp.Or(created(a).Compare(created(b)), -cmp.Compare(number(a), number(b)))
	})
}

// pinned rend l'image avec l'empreinte exacte du conteneur, si un registre la connaît.
func pinned(name string, i image.InspectResponse) (ref, digest string, known bool) {
	named, err := reference.ParseNormalizedNamed(name)
	if err != nil || !fromRegistry(i) {
		return name, "", false
	}
	ref = reference.FamiliarString(reference.TagNameOnly(reference.TrimNamed(named)))
	if tagged, ok := named.(reference.Tagged); ok {
		ref = reference.FamiliarName(named) + ":" + tagged.Tag()
	}
	if d, ok := named.(reference.Digested); ok {
		return ref, d.Digest().String(), true
	}
	for _, x := range i.RepoDigests {
		other, err := reference.ParseNormalizedNamed(x)
		if err != nil || other.Name() != named.Name() {
			continue
		}
		if d, ok := other.(reference.Digested); ok {
			return ref, d.Digest().String(), true
		}
	}
	return name, "", false
}

// fromRegistry dit si une image vient d'un registre. Le stockage récent de
// Docker donne une empreinte même à une image construite ici.
func fromRegistry(i image.InspectResponse) bool {
	if i.Identity != nil {
		return len(i.Identity.Pull) > 0
	}
	return len(i.RepoDigests) > 0
}

// composedSpec traduit des conteneurs en description Swarm : ce que l'image fixe
// déjà en est retiré, pour qu'une prochaine version puisse le changer.
func composedSpec(id string, list []container.InspectResponse, img image.InspectResponse) composeUnit {
	slices.SortFunc(list, func(a, b container.InspectResponse) int { return cmp.Compare(number(a), number(b)) })
	last := newest(list)
	x, h := last.Config, last.HostConfig
	c := composeUnit{id: id, project: x.Labels[labelProject], name: x.Labels[labelComposed], list: list, restart: restartText(h.RestartPolicy)}
	note := func(text string) { c.notes = core.AddOnce(c.notes, text) }
	refuse := func(text string) { c.refused = core.AddOnce(c.refused, text) }
	base := &container.Config{}
	if b := img.Config; b != nil {
		base.Env, base.Cmd, base.Entrypoint, base.User, base.WorkingDir, base.Labels, base.StopSignal = b.Env, b.Cmd, b.Entrypoint, b.User, b.WorkingDir, b.Labels, b.StopSignal
		if k := b.Healthcheck; k != nil {
			base.Healthcheck = &container.HealthConfig{Test: k.Test, Interval: k.Interval, Timeout: k.Timeout, StartPeriod: k.StartPeriod, StartInterval: k.StartInterval, Retries: k.Retries}
		}
	}

	s := &swarm.ContainerSpec{
		Image: x.Image, Env: slices.DeleteFunc(slices.Clone(x.Env), func(e string) bool { return slices.Contains(base.Env, e) }),
		TTY: x.Tty, OpenStdin: x.OpenStdin, ReadOnly: h.ReadonlyRootfs, Init: h.Init, Groups: h.GroupAdd,
		CapabilityAdd: h.CapAdd, CapabilityDrop: h.CapDrop, Sysctls: h.Sysctls, Ulimits: h.Ulimits, OomScoreAdj: int64(h.OomScoreAdj),
		Labels: ownLabels(x.Labels, base.Labels),
	}
	switch {
	case !slices.Equal(x.Entrypoint, base.Entrypoint):
		s.Command, s.Args = x.Entrypoint, x.Cmd
	case !slices.Equal(x.Cmd, base.Cmd):
		s.Args = x.Cmd
	}
	if x.User != base.User {
		s.User = x.User
	}
	if x.WorkingDir != base.WorkingDir {
		s.Dir = x.WorkingDir
	}
	if x.StopSignal != base.StopSignal {
		s.StopSignal = x.StopSignal
	}
	// Sans nom choisi, Docker prend le début de l'identifiant du conteneur.
	if !strings.HasPrefix(last.ID, x.Hostname) && !container.NetworkMode(h.NetworkMode).IsHost() {
		s.Hostname = x.Hostname
	}
	if x.StopTimeout != nil {
		d := time.Duration(*x.StopTimeout) * time.Second
		s.StopGracePeriod = &d
	}
	if k := x.Healthcheck; k != nil && !sameHealth(k, base.Healthcheck) {
		s.Healthcheck = k
	}
	if len(h.DNS)+len(h.DNSSearch)+len(h.DNSOptions) > 0 {
		s.DNSConfig = &swarm.DNSConfig{Nameservers: h.DNS, Search: h.DNSSearch, Options: h.DNSOptions}
	}
	for _, e := range h.ExtraHosts {
		if name, ip, ok := splitHost(e); ok {
			s.Hosts = append(s.Hosts, ip+" "+name)
		}
	}
	for _, o := range h.SecurityOpt {
		key, value, _ := strings.Cut(strings.Replace(o, ":", "=", 1), "=")
		p := s.Privileges
		if p == nil {
			p = &swarm.Privileges{}
		}
		switch {
		case key == "no-new-privileges" && value == "false":
			continue
		case key == "no-new-privileges":
			p.NoNewPrivileges = true
		case key == "seccomp" && value == "unconfined":
			p.Seccomp = &swarm.SeccompOpts{Mode: swarm.SeccompModeUnconfined}
		case key == "apparmor" && value == "unconfined":
			p.AppArmor = &swarm.AppArmorOpts{Mode: swarm.AppArmorModeDisabled}
		default:
			refuse("l'option de sécurité « " + key + " » n'a pas d'équivalent.")
			continue
		}
		s.Privileges = p
	}
	c.mounts(s, last)

	private := func(on bool, why string) {
		if on {
			refuse(why)
		}
	}
	private(h.Privileged, "il tourne en mode privilégié (privileged), ce qui n'est pas repris.")
	private(len(h.Devices)+len(h.DeviceRequests)+len(h.DeviceCgroupRules) > 0, "il utilise un appareil du serveur (devices, gpus), ce qui n'est pas repris.")
	private(h.PidMode != "", "il voit les programmes du serveur ou d'un autre conteneur (pid).")
	private(h.IpcMode.IsHost() || h.IpcMode.IsContainer(), "il partage la mémoire du serveur ou d'un autre conteneur (ipc).")
	private(h.UTSMode.IsHost() || h.UsernsMode.IsHost(), "il partage un espace système du serveur (uts ou userns).")
	if m := container.NetworkMode(h.NetworkMode); m.IsContainer() || m.IsNone() {
		why := closedMode(string(m))
		refuse(strings.ToLower(why[:1]) + why[1:])
	}
	private(h.Runtime != "" && h.Runtime != "runc", "il demande le moteur « "+h.Runtime+" ».")
	if len(h.Links) > 0 {
		note("Ses « links » ne sont pas repris : il joint les autres services par leur nom.")
	}

	names := map[string]string{labelStack: c.project}
	labels := maps.Clone(names)
	if tagged, _, _ := strings.Cut(x.Image, "@"); tagged != "" {
		labels[labelImage] = tagged
	}
	for k, v := range s.Labels {
		if strings.HasPrefix(k, "traefik.") {
			labels[k] = v // Traefik lit celles du service, pas celles du conteneur
			note("Traefik ne lira ses étiquettes que si son mode Swarm est activé.")
		}
	}
	s.Labels = merge(s.Labels, names)
	c.spec = swarm.ServiceSpec{Annotations: swarm.Annotations{Name: c.full(), Labels: labels}, TaskTemplate: swarm.TaskSpec{ContainerSpec: s, RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionAny}}}
	t := &c.spec.TaskTemplate
	res := &swarm.ResourceRequirements{Limits: &swarm.Limit{NanoCPUs: h.NanoCPUs, MemoryBytes: h.Memory}, Reservations: &swarm.Resources{MemoryBytes: h.MemoryReservation}}
	if h.NanoCPUs == 0 && h.CPUQuota > 0 {
		res.Limits.NanoCPUs = h.CPUQuota * 1e9 / cmp.Or(h.CPUPeriod, 100_000)
	}
	if h.PidsLimit != nil && *h.PidsLimit > 0 {
		res.Limits.Pids = *h.PidsLimit
	}
	if *res.Limits == (swarm.Limit{}) {
		res.Limits = nil
	}
	if h.MemoryReservation == 0 {
		res.Reservations = nil
	}
	if res.Limits != nil || res.Reservations != nil {
		t.Resources = res
	}
	if l := h.LogConfig; l.Type != "" && (l.Type != "json-file" || len(l.Config) > 0) {
		t.LogDriver = &swarm.Driver{Name: string(l.Type), Options: l.Config}
	}
	n := uint64(len(list))
	c.spec.Mode.Replicated = &swarm.ReplicatedService{Replicas: &n}

	for p := range x.ExposedPorts {
		if p.Proto() == network.TCP {
			c.exposes = append(c.exposes, int(p.Num()))
		}
	}
	slices.Sort(c.exposes)
	c.openings()
	c.reaches()
	for _, y := range list {
		if y.State.Running && !y.State.Restarting {
			c.running++
		}
		c.sick = c.sick || y.State.Running && y.State.Health != nil && y.State.Health.Status == container.Unhealthy
	}
	if policy := h.RestartPolicy.Name; c.running > 0 && policy != container.RestartPolicyAlways && policy != container.RestartPolicyUnlessStopped {
		note("Rien ne le relançait après une panne ou un redémarrage du serveur. Il sera désormais relancé.")
	} else if c.running == 0 {
		t.RestartPolicy.Condition = swarm.RestartPolicyConditionNone
		if h.RestartPolicy.IsAlways() || h.RestartPolicy.IsUnlessStopped() {
			t.RestartPolicy.Condition = swarm.RestartPolicyConditionAny
		}
	}
	for part := range strings.SplitSeq(x.Labels[labelDepends], ",") {
		if name, _, _ := strings.Cut(part, ":"); name != "" {
			c.needs = append(c.needs, name)
		}
	}
	return c
}

func ownLabels(all, base map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range all {
		if strings.HasPrefix(k, composePrefix) || strings.HasPrefix(k, "desktop.docker.io/") || base[k] == v {
			continue
		}
		out[k] = v
	}
	return out
}

func sameHealth(a, b *container.HealthConfig) bool {
	return b != nil && slices.Equal(a.Test, b.Test) && a.Interval == b.Interval && a.Timeout == b.Timeout && a.StartPeriod == b.StartPeriod && a.Retries == b.Retries
}

// splitHost lit « nom:adresse » ou « nom=adresse ». L'adresse peut être en IPv6.
func splitHost(s string) (name, ip string, ok bool) {
	i := strings.IndexAny(s, ":=")
	if i <= 0 {
		return "", "", false
	}
	return s[:i], strings.Trim(s[i+1:], "[]"), true
}

func restartText(p container.RestartPolicy) string {
	if p.Name == container.RestartPolicyOnFailure && p.MaximumRetryCount > 0 {
		return string(p.Name) + ":" + strconv.Itoa(p.MaximumRetryCount)
	}
	return cmp.Or(string(p.Name), string(container.RestartPolicyDisabled))
}

func restartPolicy(s string) container.RestartPolicy {
	name, count, _ := strings.Cut(s, ":")
	n, _ := strconv.Atoi(count)
	return container.RestartPolicy{Name: container.RestartPolicyMode(cmp.Or(name, "no")), MaximumRetryCount: n}
}

// Anonymous reconnaît le nom qu'invente Docker pour un volume qui n'en a pas.
func Anonymous(name string) bool {
	return len(name) == 64 && strings.Trim(name, "0123456789abcdef") == ""
}

func (c *composeUnit) mounts(s *swarm.ContainerSpec, last container.InspectResponse) {
	h := last.HostConfig
	extra := func(target string) mount.Mount {
		if i := slices.IndexFunc(h.Mounts, func(m mount.Mount) bool { return m.Target == target }); i >= 0 {
			return h.Mounts[i]
		}
		return mount.Mount{}
	}
	for _, m := range last.Mounts {
		x := mount.Mount{Type: m.Type, Source: m.Source, Target: m.Destination, ReadOnly: !m.RW}
		more := extra(m.Destination)
		switch m.Type {
		case mount.TypeVolume:
			if x.Source = m.Name; Anonymous(m.Name) {
				if len(c.list) > 1 {
					c.notes = core.AddOnce(c.notes, "Chacune de ses copies avait son propre volume sans nom sur "+m.Destination+". Il repart vide.")
					continue
				}
				c.notes = core.AddOnce(c.notes, "Les données de "+m.Destination+" sont dans un volume sans nom. Elles sont gardées.")
			}
			if more.VolumeOptions != nil && more.VolumeOptions.Subpath != "" {
				x.VolumeOptions = &mount.VolumeOptions{Subpath: more.VolumeOptions.Subpath}
			}
		case mount.TypeBind:
			if p := mount.Propagation(m.Propagation); p != "" && p != mount.PropagationRPrivate {
				x.BindOptions = &mount.BindOptions{Propagation: p}
			}
		case mount.TypeTmpfs:
			x.Source, x.TmpfsOptions = "", more.TmpfsOptions
		default:
			c.refused = core.AddOnce(c.refused, "le volume de type « "+string(m.Type)+" » n'est pas repris.")
			continue
		}
		s.Mounts = append(s.Mounts, x)
	}
	for _, target := range slices.Sorted(maps.Keys(h.Tmpfs)) {
		m := mount.Mount{Type: mount.TypeTmpfs, Target: target}
		for o := range strings.SplitSeq(h.Tmpfs[target], ",") {
			if v, ok := strings.CutPrefix(o, "size="); ok {
				if n := sizeOf(v); n > 0 {
					m.TmpfsOptions = &mount.TmpfsOptions{SizeBytes: n}
				}
			}
		}
		s.Mounts = append(s.Mounts, m)
	}
	taken := func(target string) bool {
		return slices.ContainsFunc(s.Mounts, func(m mount.Mount) bool { return path.Clean(m.Target) == target })
	}
	if h.ShmSize > 0 && h.ShmSize != usualShm && !taken("/dev/shm") {
		s.Mounts = append(s.Mounts, mount.Mount{Type: mount.TypeTmpfs, Target: "/dev/shm", TmpfsOptions: &mount.TmpfsOptions{SizeBytes: h.ShmSize}})
	}
	slices.SortFunc(s.Mounts, func(a, b mount.Mount) int { return cmp.Compare(a.Target, b.Target) })
}

// sizeOf lit « 64m » ou « 1073741824 ».
func sizeOf(s string) int64 {
	n, unit := strings.TrimRight(strings.ToLower(s), "bkmg"), int64(1)
	switch strings.TrimSuffix(strings.ToLower(s[len(n):]), "b") {
	case "k":
		unit = 1 << 10
	case "m":
		unit = 1 << 20
	case "g":
		unit = 1 << 30
	}
	v, _ := strconv.ParseInt(n, 10, 64)
	return v * unit
}

// chosen rend le port public d'un conteneur. Dans une plage (« 8000-8001 »), Docker
// a pris le premier libre : seul le conteneur en marche le sait.
func chosen(y container.InspectResponse, port network.Port, b network.PortBinding) int {
	if strings.Contains(b.HostPort, "-") && y.NetworkSettings != nil {
		for _, x := range y.NetworkSettings.Ports[port] {
			b.HostPort = x.HostPort
		}
	}
	n, _ := strconv.Atoi(b.HostPort)
	return n
}

// openings range les ports ouverts : au monde, ou au serveur seul.
func (c *composeUnit) openings() {
	for _, y := range c.list {
		for port, bindings := range y.HostConfig.PortBindings {
			for _, b := range bindings {
				published := chosen(y, port, b)
				target, all := int(port.Num()), !b.HostIP.IsValid() || b.HostIP.IsUnspecified()
				switch {
				case published == 0:
					c.notes = core.AddOnce(c.notes, fmt.Sprintf("Docker choisissait lui-même le port public de %d. Il n'est pas repris : ouvrez-en un depuis sa fiche.", target))
				case all:
					p := core.DraftPort{Target: target, Published: published, Protocol: string(port.Proto()), Mode: "host"}
					if !slices.Contains(c.ports, p) {
						c.ports = append(c.ports, p)
					}
				case b.HostIP.IsLoopback() && port.Proto() == network.TCP:
					l := core.MoveLocal{Port: published, Target: target}
					if !slices.Contains(c.locals, l) {
						c.locals = append(c.locals, l)
					}
				default:
					c.notes = core.AddOnce(c.notes, fmt.Sprintf("Le port %d n'était ouvert que sur l'adresse %s. Il reste fermé, plutôt que d'être ouvert à tout Internet.", published, b.HostIP))
				}
			}
		}
	}
	if len(c.list) > 1 {
		for i := range c.ports {
			c.ports[i].Mode = "ingress" // plusieurs copies ne peuvent pas tenir le même port
		}
	}
	slices.SortFunc(c.ports, func(a, b core.DraftPort) int {
		return cmp.Or(cmp.Compare(a.Published, b.Published), cmp.Compare(a.Protocol, b.Protocol))
	})
	slices.SortFunc(c.locals, func(a, b core.MoveLocal) int { return cmp.Compare(a.Port, b.Port) })
}

// reaches réunit les réseaux et les noms du service.
func (c *composeUnit) reaches() {
	for _, y := range c.list {
		if y.NetworkSettings == nil {
			continue
		}
		for name, e := range y.NetworkSettings.Networks {
			if e == nil {
				continue
			}
			i := slices.IndexFunc(c.nets, func(n composeNet) bool { return n.name == name })
			if i < 0 {
				i = len(c.nets)
				c.nets = append(c.nets, composeNet{id: e.NetworkID, name: name})
			}
			names := append(slices.Clone(e.Aliases), c.name, strings.TrimPrefix(y.Name, "/"))
			for _, a := range names {
				// Docker ajoute de lui-même le début de l'identifiant du conteneur.
				if a != "" && !(len(a) == 12 && strings.HasPrefix(y.ID, a)) {
					c.nets[i].names = core.AddOnce(c.nets[i].names, a)
				}
			}
			slices.Sort(c.nets[i].names)
			if e.IPAMConfig != nil && (e.IPAMConfig.IPv4Address.IsValid() || e.IPAMConfig.IPv6Address.IsValid()) {
				c.nets[i].fixed = true
			}
		}
	}
	slices.SortFunc(c.nets, func(a, b composeNet) int { return cmp.Compare(a.name, b.name) })
}

// print change dès qu'un réglage qui compte change, mais pas quand le conteneur
// est seulement arrêté ou recréé à l'identique.
func (c composeUnit) print() string {
	spec := cloneSpec(c.spec)
	spec.TaskTemplate.RestartPolicy = nil
	for _, n := range c.nets {
		spec.TaskTemplate.Networks = append(spec.TaskTemplate.Networks, swarm.NetworkAttachmentConfig{Target: n.name, Aliases: n.names})
	}
	sum := sha256.Sum256([]byte(printOf(spec) + fmt.Sprint(c.ports, c.locals)))
	return hex.EncodeToString(sum[:])
}

// gateway rend l'adresse du serveur vue d'un conteneur, que Docker appelle
// « host-gateway ».
func (r *Reader) gateway(ctx context.Context) string {
	res, err := r.docker.NetworkInspect(ctx, "bridge", client.NetworkInspectOptions{})
	if err != nil {
		return ""
	}
	for _, x := range res.Network.IPAM.Config {
		if x.Gateway.IsValid() && x.Gateway.Is4() {
			return x.Gateway.String()
		}
	}
	return ""
}

// inOrder range des services pour qu'aucun ne démarre avant ceux dont il dépend.
func inOrder(list []composeUnit) []composeUnit {
	out := []composeUnit{}
	for len(list) > 0 {
		at := slices.IndexFunc(list, func(c composeUnit) bool {
			return !slices.ContainsFunc(list, func(o composeUnit) bool {
				return o.id != c.id && o.project == c.project && slices.Contains(c.needs, o.name)
			})
		})
		at = max(at, 0) // une boucle : n'importe lequel
		out = append(out, list[at])
		list = slices.Delete(slices.Clone(list), at, at+1)
	}
	return out
}
