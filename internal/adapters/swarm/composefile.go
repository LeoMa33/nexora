package swarm

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/template"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

// wantedNetwork, wantedFile : ce qu'une stack doit trouver dans Swarm.
type (
	wantedNetwork struct {
		name     string
		external bool
		opts     types.NetworkConfig
	}
	wantedFile struct {
		name     string
		external bool
		content  string // connu seulement si le fichier ou l'utilisateur le donne
		need     core.Need
	}
	parsedStack struct {
		stack    string
		specs    []swarm.ServiceSpec // réseaux, secrets et fichiers y sont désignés par leur nom
		notes    map[string][]string
		exposes  map[string][]int // ports annoncés dans le fichier
		networks []wantedNetwork
		secrets  []wantedFile
		configs  []wantedFile
		needs    []core.Need
		refused  []string
	}
)

// Ce que « docker compose » sait faire et pas Swarm.
var untranslated = map[string]string{
	"container_name":   "Le nom de conteneur est ignoré : Swarm nomme lui-même ses copies.",
	"depends_on":       "L'ordre de démarrage est ignoré : Swarm lance tout en même temps et relance ce qui échoue.",
	"links":            "« links » est ignoré : les services d'un même réseau se joignent déjà par leur nom.",
	"external_links":   "« external_links » est ignoré. Utilisez un réseau commun.",
	"build":            "Swarm ne construit pas d'image : celle du champ « image » sera téléchargée.",
	"privileged":       "Le mode privilégié n'existe pas dans Swarm. Le service risque de ne pas marcher.",
	"devices":          "Swarm ne donne pas accès aux périphériques du serveur. Le service risque de ne pas marcher.",
	"gpus":             "Les cartes graphiques ne sont pas reprises. Le service risque de ne pas marcher.",
	"pid":              "Swarm n'autorise pas le partage des processus du serveur.",
	"ipc":              "Swarm n'autorise pas le partage de mémoire entre conteneurs.",
	"security_opt":     "« security_opt » n'est pas repris, sauf « no-new-privileges ».",
	"shm_size":         "« shm_size » est ignoré : la mémoire partagée reste à 64 Mio.",
	"expose":           "",
	"profiles":         "",
	"pull_policy":      "",
	"attach":           "",
	"develop":          "",
	"volumes_from":     "« volumes_from » est ignoré : les volumes de l'autre service manqueront.",
	"extends":          "« extends » n'est pas suivi : ce qui vient de l'autre service manque.",
	"network_mode":     "Ce mode réseau n'existe pas dans Swarm.",
	"mac_address":      "L'adresse MAC est ignorée.",
	"cgroup_parent":    "« cgroup_parent » est ignoré.",
	"userns_mode":      "« userns_mode » est ignoré.",
	"label_file":       "« label_file » n'est pas lu : ses étiquettes manqueront.",
	"platform":         "« platform » est ignoré.",
	"post_start":       "« post_start » est ignoré : ces commandes ne seront pas lancées.",
	"pre_stop":         "« pre_stop » est ignoré : ces commandes ne seront pas lancées.",
	"mem_swappiness":   "",
	"memswap_limit":    "",
	"oom_score_adj":    "",
	"oom_kill_disable": "",
}

var translated = strings.Fields(`image command entrypoint environment env_file ports expose volumes networks secrets configs labels
	deploy restart scale healthcheck hostname user working_dir group_add tty stdin_open read_only stop_signal stop_grace_period
	cap_add cap_drop sysctls init extra_hosts dns dns_search dns_opt ulimits logging mem_limit mem_reservation cpus pids_limit tmpfs`)

// parseStack traduit un fichier Compose. Il ne lit aucun autre fichier et ne
// consulte pas Docker.
func parseStack(ctx context.Context, o core.ImportOrder) (parsedStack, error) {
	out := parsedStack{stack: o.Stack, notes: map[string][]string{}, exposes: map[string][]int{}}
	var tree map[string]any
	if err := yaml.Unmarshal([]byte(o.Text), &tree); err != nil {
		return out, core.Refusal("Ce fichier n'est pas du YAML valide : " + strings.TrimPrefix(err.Error(), "yaml: "))
	}
	if len(tree) == 0 || tree["services"] == nil {
		return out, core.Refusal("Ce fichier ne contient aucun service. Un fichier Compose a une section « services ».")
	}
	if tree["include"] != nil {
		out.refused = append(out.refused, "Ce fichier en inclut d'autres (« include »). Importez-les un par un ou réunissez-les.")
	}
	env, err := dotenv.Parse(strings.NewReader(o.Env))
	if err != nil {
		return out, core.Refusal("Le contenu du fichier .env est illisible : " + err.Error())
	}
	vars := template.ExtractVariables(tree, nil)
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		v := vars[name]
		if _, ok := env[name]; ok {
			continue
		}
		if given, ok := o.Values["variable/"+name]; ok {
			env[name] = given
			continue
		}
		if v.DefaultValue == "" && v.PresenceValue == "" {
			out.needs = append(out.needs, core.Need{Key: "variable/" + name, Kind: "variable", Name: name})
			env[name] = "" // de quoi lire la suite du fichier
		}
	}
	p, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir: "/", Environment: env,
		ConfigFiles: []types.ConfigFile{{Filename: "compose.yaml", Content: []byte(o.Text)}},
	}, func(l *loader.Options) {
		l.SetProjectName(strings.ToLower(o.Stack), true)
		l.SkipInclude, l.SkipExtends, l.SkipResolveEnvironment, l.SkipResolveLabels = true, true, true, true
		l.ResolvePaths, l.SkipConsistencyCheck = false, true
		l.Profiles = []string{"*"}
	})
	if err != nil {
		if len(out.needs) > 0 { // un port vide, par exemple : demander d'abord la valeur
			return out, nil
		}
		return out, core.Refusal("Ce fichier Compose est refusé : " + strings.TrimPrefix(err.Error(), "validating compose.yaml: "))
	}
	raws, _ := tree["services"].(map[string]any)
	b := &builder{out: &out, p: p, o: o, env: env, names: map[string]string{}}
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		keys, _ := raws[name].(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			if slices.Contains(translated, k) || strings.HasPrefix(k, "x-") {
				continue
			}
			note, known := untranslated[k]
			if k == "network_mode" && s.NetworkMode == "host" {
				continue
			}
			if k == "security_opt" && !slices.ContainsFunc(s.SecurityOpt, func(o string) bool { return !strings.HasPrefix(o, "no-new-privileges") }) {
				continue
			}
			if !known {
				note = "« " + k + " » n'est pas repris."
			}
			b.note(name, note)
		}
		if len(s.Profiles) > 0 {
			b.note(name, "Ce service a un profil ("+strings.Join(s.Profiles, ", ")+") : Compose ne le lancerait que sur demande, Swarm le lancera.")
		}
		out.exposes[name] = exposed(s.Expose)
		for _, p := range s.Ports {
			if cmp.Or(p.Protocol, "tcp") == "tcp" {
				out.exposes[name] = append(out.exposes[name], int(p.Target))
			}
		}
		out.specs = append(out.specs, b.service(name, s))
	}
	return out, nil
}

type builder struct {
	out   *parsedStack
	p     *types.Project
	o     core.ImportOrder
	env   map[string]string
	names map[string]string // réseaux déjà déclarés
}

func (b *builder) note(service, text string) {
	if text != "" && !slices.Contains(b.out.notes[service], text) {
		b.out.notes[service] = append(b.out.notes[service], text)
	}
}

func (b *builder) refuse(service, text string) {
	b.out.refused = append(b.out.refused, service+" : "+text)
}

// ask demande une information une seule fois et renvoie la réponse s'il y en a une.
func (b *builder) ask(kind, name string) (string, bool) {
	n := core.Need{Key: kind + "/" + name, Kind: kind, Name: name}
	if v, ok := b.o.Values[n.Key]; ok && v != "" {
		return v, true
	}
	if !slices.Contains(b.out.needs, n) {
		b.out.needs = append(b.out.needs, n)
	}
	return "", false
}

func (b *builder) service(name string, s types.ServiceConfig) swarm.ServiceSpec {
	stack := map[string]string{labelStack: b.o.Stack}
	c := &swarm.ContainerSpec{
		Image: s.Image, Command: s.Entrypoint, Args: s.Command, Hostname: s.Hostname, User: s.User, Dir: s.WorkingDir,
		Groups: s.GroupAdd, TTY: s.Tty, OpenStdin: s.StdinOpen, ReadOnly: s.ReadOnly, StopSignal: s.StopSignal, Init: s.Init,
		CapabilityAdd: s.CapAdd, CapabilityDrop: s.CapDrop, Sysctls: s.Sysctls, Labels: merge(s.Labels, stack),
		StopGracePeriod: duration(s.StopGracePeriod), Healthcheck: b.health(s.HealthCheck),
	}
	if c.Image == "" {
		b.refuse(name, "aucune image. Swarm ne construit pas d'image, publiez-la dans un registre et ajoutez « image ».")
	}
	if slices.ContainsFunc(s.SecurityOpt, func(x string) bool {
		return strings.HasPrefix(x, "no-new-privileges") && !strings.HasSuffix(x, "false")
	}) {
		c.Privileges = &swarm.Privileges{NoNewPrivileges: true}
	}
	c.Env = b.environment(name, s)
	for _, h := range slices.Sorted(maps.Keys(s.ExtraHosts)) {
		for _, ip := range s.ExtraHosts[h] {
			if ip == "host-gateway" {
				b.note(name, "« "+h+":host-gateway » n'existe pas dans Swarm : ce nom ne sera pas connu du service.")
				continue
			}
			c.Hosts = append(c.Hosts, ip+" "+h)
		}
	}
	if len(s.DNS)+len(s.DNSSearch)+len(s.DNSOpts) > 0 {
		c.DNSConfig = &swarm.DNSConfig{Search: s.DNSSearch, Options: s.DNSOpts}
		for _, x := range s.DNS {
			if ip, err := netip.ParseAddr(x); err == nil {
				c.DNSConfig.Nameservers = append(c.DNSConfig.Nameservers, ip)
			}
		}
	}
	for _, u := range slices.Sorted(maps.Keys(s.Ulimits)) {
		x := s.Ulimits[u]
		c.Ulimits = append(c.Ulimits, &container.Ulimit{Name: u, Soft: int64(cmp.Or(x.Soft, x.Single)), Hard: int64(cmp.Or(x.Hard, x.Single))})
	}
	b.mounts(name, s, c)
	b.files(name, s, c)

	spec := swarm.ServiceSpec{
		Annotations:  swarm.Annotations{Name: b.o.Stack + "_" + name, Labels: merge(stack, map[string]string{labelImage: s.Image})},
		TaskTemplate: swarm.TaskSpec{ContainerSpec: c, RestartPolicy: &swarm.RestartPolicy{Condition: restartOf(s.Restart)}},
		EndpointSpec: &swarm.EndpointSpec{Mode: swarm.ResolutionModeVIP, Ports: b.ports(name, s)},
	}
	if l := s.Logging; l != nil {
		spec.TaskTemplate.LogDriver = &swarm.Driver{Name: l.Driver, Options: l.Options}
	}
	b.networks(name, s, &spec.TaskTemplate)
	b.deploy(name, s, &spec)
	return spec
}

func (b *builder) environment(name string, s types.ServiceConfig) []string {
	all := map[string]string{}
	for _, f := range s.EnvFiles {
		text, ok := b.ask("envfile", f.Path)
		if !ok {
			continue
		}
		vars, err := dotenv.Parse(strings.NewReader(text))
		if err != nil {
			b.refuse(name, "le contenu de "+f.Path+" est illisible.")
		}
		maps.Copy(all, vars)
	}
	for k, v := range s.Environment {
		if v != nil {
			all[k] = *v
		} else if given, ok := b.env[k]; ok {
			all[k] = given // « - NOM » reprend la variable du .env
		} else if given, ok := b.ask("variable", k); ok {
			all[k] = given
		}
	}
	out := []string{}
	for _, k := range slices.Sorted(maps.Keys(all)) {
		out = append(out, k+"="+all[k])
	}
	return out
}

func (b *builder) mounts(name string, s types.ServiceConfig, c *swarm.ContainerSpec) {
	for _, t := range s.Tmpfs {
		target, _, _ := strings.Cut(t, ":")
		c.Mounts = append(c.Mounts, mount.Mount{Type: mount.TypeTmpfs, Target: target})
	}
	for _, v := range s.Volumes {
		m := mount.Mount{Type: mount.Type(v.Type), Source: v.Source, Target: v.Target, ReadOnly: v.ReadOnly}
		switch v.Type {
		case "volume":
			o := &mount.VolumeOptions{Labels: map[string]string{labelStack: b.o.Stack}}
			if v.Volume != nil {
				o.NoCopy, o.Subpath = v.Volume.NoCopy, v.Volume.Subpath
			}
			if def, ok := b.p.Volumes[v.Source]; ok && v.Source != "" {
				m.Source = b.scoped(v.Source, def.Name)
				if bool(def.External) {
					o.Labels = nil
				} else {
					o.Labels = merge(def.Labels, o.Labels)
					if def.Driver != "" || len(def.DriverOpts) > 0 {
						o.DriverConfig = &mount.Driver{Name: cmp.Or(def.Driver, "local"), Options: def.DriverOpts}
					}
				}
			} else if v.Source != "" {
				b.refuse(name, "le volume "+v.Source+" n'est pas déclaré dans la section « volumes ».")
			}
			m.VolumeOptions = o
		case "bind":
			if strings.HasPrefix(v.Source, "~") {
				b.refuse(name, "le chemin "+v.Source+" dépend de l'utilisateur. Écrivez le chemin complet.")
			} else if !strings.HasPrefix(v.Source, "/") {
				folder := b.o.Folder
				if folder == "" {
					b.ask("folder", "projet")
				} else if !strings.HasPrefix(folder, "/") {
					b.refuse(name, "le dossier du projet doit commencer par « / ».")
				}
				m.Source = path.Join("/", folder, v.Source)
			}
			if v.Bind != nil && v.Bind.Propagation != "" {
				m.BindOptions = &mount.BindOptions{Propagation: mount.Propagation(v.Bind.Propagation)}
			}
			if !strings.HasSuffix(v.Source, ".sock") {
				b.note(name, "Swarm ne crée pas le dossier "+m.Source+" : il doit déjà exister sur le serveur.")
			}
		case "tmpfs":
			if v.Tmpfs != nil {
				m.TmpfsOptions = &mount.TmpfsOptions{SizeBytes: int64(v.Tmpfs.Size)}
			}
		default:
			b.refuse(name, "le type de volume « "+v.Type+" » n'est pas repris.")
			continue
		}
		c.Mounts = append(c.Mounts, m)
	}
}

// scoped donne à une ressource le nom que « docker stack deploy » lui donnerait.
func (b *builder) scoped(key, name string) string {
	auto := strings.ToLower(b.o.Stack) + "_" + key
	if name != "" && name != auto {
		return name
	}
	return b.o.Stack + "_" + key
}

func (b *builder) files(name string, s types.ServiceConfig, c *swarm.ContainerSpec) {
	for _, x := range s.Secrets {
		def, ok := b.p.Secrets[x.Source]
		if !ok {
			b.refuse(name, "le secret "+x.Source+" n'est pas déclaré dans la section « secrets ».")
			continue
		}
		full := b.file("secret", x.Source, types.FileObjectConfig(def), &b.out.secrets)
		f := &swarm.SecretReferenceFileTarget{Name: strings.TrimPrefix(cmp.Or(x.Target, x.Source), "/run/secrets/"), UID: cmp.Or(x.UID, "0"), GID: cmp.Or(x.GID, "0"), Mode: 0o444}
		if x.Mode != nil {
			f.Mode = os.FileMode(*x.Mode)
		}
		c.Secrets = append(c.Secrets, &swarm.SecretReference{SecretName: full, File: f})
	}
	for _, x := range s.Configs {
		def, ok := b.p.Configs[x.Source]
		if !ok {
			b.refuse(name, "le fichier "+x.Source+" n'est pas déclaré dans la section « configs ».")
			continue
		}
		full := b.file("config", x.Source, types.FileObjectConfig(def), &b.out.configs)
		f := &swarm.ConfigReferenceFileTarget{Name: cmp.Or(x.Target, "/"+x.Source), UID: cmp.Or(x.UID, "0"), GID: cmp.Or(x.GID, "0"), Mode: 0o444}
		if x.Mode != nil {
			f.Mode = os.FileMode(*x.Mode)
		}
		c.Configs = append(c.Configs, &swarm.ConfigReference{ConfigName: full, File: f})
	}
}

func (b *builder) file(kind, key string, def types.FileObjectConfig, list *[]wantedFile) string {
	w := wantedFile{name: b.scoped(key, def.Name), external: bool(def.External), content: def.Content}
	if w.external {
		w.name = cmp.Or(def.Name, key)
	}
	if def.Environment != "" {
		w.content = b.env[def.Environment]
	}
	w.need = core.Need{Key: kind + "/" + w.name, Kind: kind, Name: w.name}
	if v := b.o.Values[w.need.Key]; v != "" {
		w.content = v
	}
	if !slices.ContainsFunc(*list, func(x wantedFile) bool { return x.name == w.name }) {
		*list = append(*list, w)
	}
	return w.name
}

func (b *builder) ports(name string, s types.ServiceConfig) []swarm.PortConfig {
	var out []swarm.PortConfig
	for _, p := range s.Ports {
		x := swarm.PortConfig{Protocol: network.IPProtocol(cmp.Or(p.Protocol, "tcp")), TargetPort: p.Target, PublishMode: swarm.PortConfigPublishMode(cmp.Or(p.Mode, "ingress"))}
		if ip, err := netip.ParseAddr(p.HostIP); err == nil && !ip.IsUnspecified() {
			b.note(name, fmt.Sprintf("Le port %s n'était ouvert que sur l'adresse %s. Swarm l'ouvrirait à tout Internet : il reste fermé.", cmp.Or(p.Published, strconv.Itoa(int(p.Target))), p.HostIP))
			continue
		}
		if p.Published != "" {
			first, last, ranged := strings.Cut(p.Published, "-")
			n, err := strconv.ParseUint(first, 10, 16)
			if err != nil || (ranged && last != first) {
				b.refuse(name, "la plage de ports "+p.Published+" n'est pas reprise. Choisissez un seul port.")
				continue
			}
			x.PublishedPort = uint32(n)
		}
		out = append(out, x)
	}
	return out
}

func (b *builder) networks(name string, s types.ServiceConfig, t *swarm.TaskSpec) {
	switch {
	case s.NetworkMode == "host" || s.NetworkMode == "none":
		t.Networks = []swarm.NetworkAttachmentConfig{{Target: s.NetworkMode}}
		return
	case s.NetworkMode != "" && s.NetworkMode != "bridge":
		b.refuse(name, "le mode réseau « "+s.NetworkMode+" » n'existe pas dans Swarm.")
	}
	joined := s.Networks
	if len(joined) == 0 {
		joined = map[string]*types.ServiceNetworkConfig{"default": nil}
	}
	for _, key := range slices.Sorted(maps.Keys(joined)) {
		def, ok := b.p.Networks[key]
		if !ok && key != "default" {
			b.refuse(name, "le réseau "+key+" n'est pas déclaré dans la section « networks ».")
			continue
		}
		full := b.scoped(key, def.Name)
		if bool(def.External) {
			full = cmp.Or(def.Name, key)
		}
		if b.names[key] == "" {
			b.names[key] = full
			b.out.networks = append(b.out.networks, wantedNetwork{name: full, external: bool(def.External), opts: def})
		}
		x := swarm.NetworkAttachmentConfig{Target: full, Aliases: []string{name}}
		if n := joined[key]; n != nil {
			for _, a := range n.Aliases {
				if !slices.Contains(x.Aliases, a) {
					x.Aliases = append(x.Aliases, a)
				}
			}
			if n.Ipv4Address != "" || n.Ipv6Address != "" {
				b.note(name, "L'adresse IP fixe est ignorée : Swarm attribue les adresses. Utilisez le nom du service.")
			}
		}
		t.Networks = append(t.Networks, x)
	}
}

func (b *builder) deploy(name string, s types.ServiceConfig, spec *swarm.ServiceSpec) {
	t := &spec.TaskTemplate
	d := s.Deploy
	if d == nil {
		d = &types.DeployConfig{}
	}
	spec.Labels = merge(d.Labels, spec.Labels)
	count := uint64(1)
	if n := cmp.Or(d.Replicas, s.Scale); n != nil {
		count = uint64(max(0, *n))
	}
	switch d.Mode {
	case "", "replicated":
		spec.Mode.Replicated = &swarm.ReplicatedService{Replicas: &count}
	case "global":
		spec.Mode.Global = &swarm.GlobalService{}
	default:
		b.refuse(name, "le mode « "+d.Mode+" » n'est pas encore repris.")
	}
	if d.EndpointMode == "dnsrr" {
		spec.EndpointSpec.Mode = swarm.ResolutionModeDNSRR
	}
	spec.UpdateConfig, spec.RollbackConfig = updateFrom(d.UpdateConfig), updateFrom(d.RollbackConfig)
	if r := d.RestartPolicy; r != nil {
		t.RestartPolicy = &swarm.RestartPolicy{Condition: swarm.RestartPolicyCondition(cmp.Or(r.Condition, "any")), Delay: duration(r.Delay), Window: duration(r.Window), MaxAttempts: r.MaxAttempts}
	}
	place := &swarm.Placement{Constraints: d.Placement.Constraints, MaxReplicas: d.Placement.MaxReplicas}
	for _, x := range d.Placement.Preferences {
		place.Preferences = append(place.Preferences, swarm.PlacementPreference{Spread: &swarm.SpreadOver{SpreadDescriptor: x.Spread}})
	}
	t.Placement = place
	limit, reserve := swarm.Limit{NanoCPUs: nano(s.CPUS), MemoryBytes: int64(s.MemLimit), Pids: s.PidsLimit}, swarm.Resources{MemoryBytes: int64(s.MemReservation)}
	if l := d.Resources.Limits; l != nil {
		limit = swarm.Limit{NanoCPUs: nano(float32(l.NanoCPUs)), MemoryBytes: int64(l.MemoryBytes), Pids: l.Pids}
	}
	if l := d.Resources.Reservations; l != nil {
		reserve = swarm.Resources{NanoCPUs: nano(float32(l.NanoCPUs)), MemoryBytes: int64(l.MemoryBytes)}
		if len(l.Devices) > 0 {
			b.note(name, "Les cartes graphiques réservées ne sont pas reprises. Le service risque de ne pas marcher.")
		}
	}
	t.Resources = &swarm.ResourceRequirements{}
	if limit != (swarm.Limit{}) {
		t.Resources.Limits = &limit
	}
	if reserve.NanoCPUs+reserve.MemoryBytes > 0 {
		t.Resources.Reservations = &reserve
	}
}

func updateFrom(u *types.UpdateConfig) *swarm.UpdateConfig {
	if u == nil {
		return nil
	}
	out := &swarm.UpdateConfig{
		Parallelism: 1, Delay: time.Duration(u.Delay), FailureAction: swarm.FailureAction(u.FailureAction),
		Monitor: time.Duration(u.Monitor), MaxFailureRatio: u.MaxFailureRatio, Order: swarm.UpdateOrder(u.Order),
	}
	if u.Parallelism != nil {
		out.Parallelism = *u.Parallelism
	}
	return out
}

func (b *builder) health(h *types.HealthCheckConfig) *container.HealthConfig {
	if h == nil {
		return nil
	}
	if h.Disable {
		return &container.HealthConfig{Test: []string{"NONE"}}
	}
	at := func(d *types.Duration) time.Duration {
		if d == nil {
			return 0
		}
		return time.Duration(*d)
	}
	out := &container.HealthConfig{Test: h.Test, Interval: at(h.Interval), Timeout: at(h.Timeout), StartPeriod: at(h.StartPeriod), StartInterval: at(h.StartInterval)}
	if h.Retries != nil {
		out.Retries = int(*h.Retries)
	}
	return out
}

var failures = regexp.MustCompile(`^on-failure`)

func restartOf(s string) swarm.RestartPolicyCondition {
	switch {
	case s == "no":
		return swarm.RestartPolicyConditionNone
	case failures.MatchString(s):
		return swarm.RestartPolicyConditionOnFailure
	}
	return swarm.RestartPolicyConditionAny
}

func duration(d *types.Duration) *time.Duration {
	if d == nil {
		return nil
	}
	x := time.Duration(*d)
	return &x
}

// nano arrondit : 0,1 cœur en simple précision donnerait 100000001.
func nano(cpus float32) int64 {
	x, _ := strconv.ParseFloat(strconv.FormatFloat(float64(cpus), 'f', -1, 32), 64)
	return int64(x*1e9 + 0.5)
}

func merge(a, b map[string]string) map[string]string {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, b)
	return out
}
