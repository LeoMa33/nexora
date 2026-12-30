package swarm

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

var (
	safeStack = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
	masked    = "valeur masquée"
)

// Le format est celui que lit « docker stack deploy ».
type (
	object map[string]any

	stackDoc struct {
		Services map[string]object `yaml:"services"`
		Networks map[string]object `yaml:"networks,omitempty"`
		Volumes  map[string]object `yaml:"volumes,omitempty"`
		Secrets  map[string]object `yaml:"secrets,omitempty"`
		Configs  map[string]object `yaml:"configs,omitempty"`
	}
)

// add écarte les réglages vides, pour un fichier qui reste lisible.
func (o object) add(key string, v any) {
	switch x := v.(type) {
	case string:
		if x == "" {
			return
		}
	case bool:
		if !x {
			return
		}
	case []string:
		if len(x) == 0 {
			return
		}
	case []object:
		if len(x) == 0 {
			return
		}
	case map[string]string:
		if len(x) == 0 {
			return
		}
	case object:
		if len(x) == 0 {
			return
		}
	case time.Duration:
		if x == 0 {
			return
		}
		v = x.String()
	case *time.Duration:
		if x == nil {
			return
		}
		v = x.String()
	case uint64:
		if x == 0 {
			return
		}
	case int64:
		if x == 0 {
			return
		}
	}
	o[key] = v
}

// stackYAML décrit une stack. hide remplace les valeurs sensibles.
func stackYAML(stack string, services []swarm.Service, networks []network.Summary, n names, hide bool) ([]byte, error) {
	doc := stackDoc{Services: map[string]object{}, Networks: map[string]object{}, Volumes: map[string]object{}, Secrets: map[string]object{}, Configs: map[string]object{}}
	short := func(name string) string {
		if s := strings.TrimPrefix(name, stack+"_"); s != "" {
			return s
		}
		return name
	}
	for _, s := range services {
		o := object{}
		spec := s.Spec
		if c := spec.TaskTemplate.ContainerSpec; c != nil {
			writeContainer(o, c, hide)
			var mounts []object
			for _, m := range c.Mounts {
				x := object{"type": string(m.Type), "target": m.Target}
				x.add("source", m.Source)
				x.add("read_only", m.ReadOnly)
				if m.Type == "volume" && m.Source != "" {
					x["source"] = short(m.Source)
					v := object{"name": m.Source}
					if m.VolumeOptions != nil && m.VolumeOptions.DriverConfig != nil {
						v.add("driver", m.VolumeOptions.DriverConfig.Name)
						v.add("driver_opts", m.VolumeOptions.DriverConfig.Options)
					}
					doc.Volumes[short(m.Source)] = v
				}
				if m.VolumeOptions != nil && m.VolumeOptions.NoCopy {
					x["volume"] = object{"nocopy": true}
				}
				if m.BindOptions != nil && m.BindOptions.Propagation != "" {
					x["bind"] = object{"propagation": string(m.BindOptions.Propagation)}
				}
				if m.TmpfsOptions != nil && m.TmpfsOptions.SizeBytes > 0 {
					x["tmpfs"] = object{"size": m.TmpfsOptions.SizeBytes}
				}
				mounts = append(mounts, x)
			}
			o.add("volumes", mounts)
			var secrets, configs []object
			for _, x := range c.Secrets {
				name := secretBase(x, n.secrets)
				f := object{"source": name}
				if x.File != nil {
					f["target"], f["uid"], f["gid"], f["mode"] = x.File.Name, x.File.UID, x.File.GID, int(x.File.Mode)
				}
				secrets = append(secrets, f)
				doc.Secrets[name] = object{"external": true}
			}
			for _, x := range c.Configs {
				f := object{"source": x.ConfigName}
				if x.File != nil {
					f["target"], f["uid"], f["gid"], f["mode"] = x.File.Name, x.File.UID, x.File.GID, int(x.File.Mode)
				}
				configs = append(configs, f)
				doc.Configs[x.ConfigName] = object{"external": true}
			}
			o.add("secrets", secrets)
			o.add("configs", configs)
		}
		joined := object{}
		for _, x := range spec.TaskTemplate.Networks {
			name := n.networks[x.Target]
			if name == "" {
				name = x.Target
			}
			key, info := short(name), object{"name": name, "external": true}
			i := slices.IndexFunc(networks, func(n network.Summary) bool { return n.Name == name })
			if i >= 0 && networks[i].Labels[labelStack] == stack {
				w := networks[i]
				info = object{"name": name, "driver": w.Driver}
				info.add("attachable", w.Attachable)
				info.add("internal", w.Internal)
				info.add("driver_opts", plainOptions(w.Options))
			}
			doc.Networks[key] = info
			// Une stack donne déjà son nom court à chaque service.
			aliases := slices.DeleteFunc(slices.Clone(x.Aliases), func(a string) bool { return a == short(spec.Name) })
			link := object{}
			link.add("aliases", aliases)
			joined[key] = link
		}
		o.add("networks", joined)
		if e := spec.EndpointSpec; e != nil {
			var ports []object
			for _, p := range e.Ports {
				x := object{"target": int(p.TargetPort), "protocol": string(p.Protocol)}
				if p.PublishedPort > 0 {
					x["published"] = int(p.PublishedPort)
				}
				x.add("mode", string(p.PublishMode))
				ports = append(ports, x)
			}
			o.add("ports", ports)
		}
		if l := spec.TaskTemplate.LogDriver; l != nil {
			x := object{"driver": l.Name}
			x.add("options", l.Options)
			o["logging"] = x
		}
		o.add("deploy", deployOf(spec, hide))
		doc.Services[short(spec.Name)] = o
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	// Dans ce format, « $ » annonce une variable à remplacer.
	return bytes.ReplaceAll(out.Bytes(), []byte("$"), []byte("$$")), nil
}

func plainOptions(o map[string]string) map[string]string {
	o = maps.Clone(o)
	delete(o, "com.docker.network.driver.overlay.vxlanid_list")
	return o
}

func writeContainer(o object, c *swarm.ContainerSpec, hide bool) {
	image, _, _ := strings.Cut(c.Image, "@")
	o["image"] = image
	args := c.Args
	if hide && core.HidesSecret(args) {
		args = []string{masked}
	}
	o.add("entrypoint", c.Command)
	o.add("command", args)
	env := map[string]string{}
	for _, e := range c.Env {
		name, value, _ := strings.Cut(e, "=")
		if hide && core.IsSensitive(name, value) {
			value = masked
		}
		env[name] = value
	}
	o.add("environment", env)
	o.add("hostname", c.Hostname)
	o.add("working_dir", c.Dir)
	o.add("user", c.User)
	o.add("group_add", c.Groups)
	o.add("tty", c.TTY)
	o.add("stdin_open", c.OpenStdin)
	o.add("read_only", c.ReadOnly)
	o.add("stop_signal", c.StopSignal)
	o.add("stop_grace_period", c.StopGracePeriod)
	o.add("cap_add", c.CapabilityAdd)
	o.add("cap_drop", c.CapabilityDrop)
	if c.Privileges != nil && c.Privileges.NoNewPrivileges {
		o["security_opt"] = []string{"no-new-privileges:true"}
	}
	o.add("sysctls", c.Sysctls)
	if c.Init != nil {
		o["init"] = *c.Init
	}
	labels := maps.Clone(c.Labels)
	delete(labels, labelStack)
	o.add("labels", veil(labels, hide))
	var hosts []string
	for _, h := range c.Hosts {
		// Docker range « adresse nom », Compose attend « nom:adresse ».
		if f := strings.Fields(h); len(f) > 1 {
			for _, name := range f[1:] {
				hosts = append(hosts, name+":"+f[0])
			}
		}
	}
	o.add("extra_hosts", hosts)
	if d := c.DNSConfig; d != nil {
		var servers []string
		for _, s := range d.Nameservers {
			servers = append(servers, s.String())
		}
		o.add("dns", servers)
		o.add("dns_search", d.Search)
	}
	if len(c.Ulimits) > 0 {
		x := object{}
		for _, u := range c.Ulimits {
			x[u.Name] = object{"soft": u.Soft, "hard": u.Hard}
		}
		o["ulimits"] = x
	}
	o.add("healthcheck", healthOf(c.Healthcheck, hide))
}

// veil masque les étiquettes qui portent un mot de passe.
func veil(labels map[string]string, hide bool) map[string]string {
	for k, v := range labels {
		if hide && core.IsSensitive(k, v) {
			labels[k] = masked
		}
	}
	return labels
}

func healthOf(h *container.HealthConfig, hide bool) object {
	x := object{}
	if h == nil {
		return x
	}
	if len(h.Test) > 0 && h.Test[0] == "NONE" {
		x["disable"] = true
		return x
	}
	test := h.Test
	if hide && len(test) > 1 && core.HidesSecret(test[1:]) {
		test = []string{test[0], masked}
	}
	x.add("test", test)
	x.add("interval", h.Interval)
	x.add("timeout", h.Timeout)
	x.add("start_period", h.StartPeriod)
	x.add("start_interval", h.StartInterval)
	if h.Retries > 0 {
		x["retries"] = h.Retries
	}
	return x
}

func deployOf(spec swarm.ServiceSpec, hide bool) object {
	d := object{}
	labels := maps.Clone(spec.Labels)
	maps.DeleteFunc(labels, func(k, _ string) bool {
		return k == labelStack || k == labelImage || k == labelReplicas || k == labelManaged
	})
	d.add("labels", veil(labels, hide))
	switch m := spec.Mode; {
	case m.Global != nil:
		d["mode"] = "global"
	case m.GlobalJob != nil:
		d["mode"] = "global-job"
	case m.ReplicatedJob != nil:
		d["mode"] = "replicated-job"
		if m.ReplicatedJob.TotalCompletions != nil {
			d["replicas"] = *m.ReplicatedJob.TotalCompletions
		}
	default:
		d["replicas"] = replicas(spec)
	}
	if e := spec.EndpointSpec; e != nil && e.Mode != "" && e.Mode != "vip" {
		d["endpoint_mode"] = string(e.Mode)
	}
	d.add("update_config", updateOf(spec.UpdateConfig))
	d.add("rollback_config", updateOf(spec.RollbackConfig))
	t := spec.TaskTemplate
	if p := t.RestartPolicy; p != nil {
		x := object{}
		x.add("condition", string(p.Condition))
		x.add("delay", p.Delay)
		x.add("window", p.Window)
		if p.MaxAttempts != nil {
			x["max_attempts"] = *p.MaxAttempts
		}
		d.add("restart_policy", x)
	}
	if p := t.Placement; p != nil {
		x := object{}
		x.add("constraints", p.Constraints)
		x.add("max_replicas_per_node", p.MaxReplicas)
		var spread []object
		for _, f := range p.Preferences {
			if f.Spread != nil {
				spread = append(spread, object{"spread": f.Spread.SpreadDescriptor})
			}
		}
		x.add("preferences", spread)
		d.add("placement", x)
	}
	if q := t.Resources; q != nil {
		x := object{}
		if l := q.Limits; l != nil {
			y := object{}
			y.add("cpus", cores(l.NanoCPUs))
			y.add("memory", size(l.MemoryBytes))
			y.add("pids", l.Pids)
			x.add("limits", y)
		}
		if l := q.Reservations; l != nil {
			y := object{}
			y.add("cpus", cores(l.NanoCPUs))
			y.add("memory", size(l.MemoryBytes))
			x.add("reservations", y)
		}
		d.add("resources", x)
	}
	return d
}

func updateOf(u *swarm.UpdateConfig) object {
	x := object{}
	if u == nil {
		return x
	}
	x["parallelism"] = u.Parallelism
	x.add("delay", u.Delay)
	x.add("failure_action", string(u.FailureAction))
	x.add("monitor", u.Monitor)
	x.add("order", string(u.Order))
	if u.MaxFailureRatio > 0 {
		x["max_failure_ratio"] = u.MaxFailureRatio
	}
	return x
}

func cores(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(n)/1e9, 'f', -1, 64)
}

func size(n int64) string {
	switch {
	case n == 0:
		return ""
	case n%(1<<30) == 0:
		return strconv.FormatInt(n>>30, 10) + "G"
	case n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + "M"
	}
	return strconv.FormatInt(n, 10)
}

func stackHeader(stack string) string {
	file := stackPath(stack)
	return "# Stack « " + stack + " », tenue à jour par Nexora avec les changements faits depuis son interface.\n" +
		"# Modifier ce fichier ne change rien : Nexora le réécrit. Copiez-le pour en faire le vôtre.\n" +
		"# Pour redéployer sans Nexora : docker stack deploy -c " + SaveDir + "/" + file + " " + stack + "\n" +
		"# La valeur des secrets n'y est pas : ils doivent exister dans Swarm.\n\n"
}

func stackPath(stack string) string { return "stacks/" + stack + ".yml" }

// byName garde les noms tels quels, pour une description qui ne part pas
// encore vers Docker.
var byName = finder{
	network: func(name string) (string, error) { return name, nil },
	secret:  func(name string) (string, string, error) { return "", name, nil },
	config:  func(string) (string, error) { return "", nil },
}

// wanted réunit par stack les services tels que Nexora les veut : leur état
// actuel, plus les réglages qu'un redéploiement a fait perdre.
func (r *Reader) wanted(ctx context.Context) (map[string][]swarm.Service, []network.Summary, names, error) {
	n, err := r.names(ctx)
	if err != nil {
		return nil, nil, n, err
	}
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return nil, nil, n, err
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return nil, nil, n, err
	}
	// Le fichier désigne tout par son nom : rien à chercher ni à créer.
	out := map[string][]swarm.Service{}
	for _, s := range services.Items {
		stack := s.Spec.Labels[labelStack]
		if stack == "" || isOwn(s.Spec.Name, s.Spec.Labels) || !safeStack.MatchString(stack) {
			continue
		}
		key := recordKey(s.Spec.Name, false)
		if c, ok := r.memory.get(key); ok && len(c.Changes) > 0 {
			s.Spec = cloneSpec(s.Spec)
			for _, l := range r.memory.lost(key, func() facets { return facetsOf(s.Spec, n) }) {
				if err := put(&s.Spec, l.Key, c.Changes[l.Key].After, n, byName); err != nil {
					return nil, nil, n, fmt.Errorf("décrire %s : %w", s.Spec.Name, err)
				}
			}
		}
		out[stack] = append(out[stack], s)
	}
	return out, networks.Items, n, nil
}

// saveStacks écrit les fichiers qui ont changé et garde une copie datée du précédent.
func (r *Reader) saveStacks(ctx context.Context) error {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil || !info.Info.Swarm.ControlAvailable {
		return err
	}
	stacks, networks, n, err := r.wanted(ctx)
	if err != nil {
		return err
	}
	files, now := map[string][]byte{}, map[string]string{}
	for stack, services := range stacks {
		text, err := stackYAML(stack, services, networks, n, false)
		if err != nil {
			return err
		}
		if now[stack] = stackHeader(stack) + string(text); now[stack] == r.memory.files[stack] {
			continue
		}
		if r.memory.files[stack] == "" { // après un démarrage, comparer au disque
			old, err := r.memory.disk.read(ctx, stackPath(stack))
			if err != nil {
				return err
			}
			if r.memory.files[stack] = string(old); now[stack] == string(old) {
				continue
			}
		}
		files[stackPath(stack)] = []byte(now[stack])
		if old := r.memory.files[stack]; old != "" {
			files["stacks/anciens/"+stack+"."+time.Now().UTC().Format("2006-01-02-150405")+".yml"] = []byte(old)
		}
	}
	if len(files) == 0 {
		return nil
	}
	if err := r.memory.disk.write(ctx, files); err != nil {
		return err
	}
	maps.Copy(r.memory.files, now)
	return nil
}

// StackFile montre la stack telle que le fichier la décrit, sans les valeurs
// sensibles.
func (r *Reader) StackFile(ctx context.Context, stack string) (core.StackFile, error) {
	stacks, networks, n, err := r.wanted(ctx)
	if err != nil {
		return core.StackFile{}, err
	}
	services := stacks[stack]
	if services == nil {
		return core.StackFile{}, core.ErrNotFound
	}
	text, err := stackYAML(stack, services, networks, n, true)
	return core.StackFile{Path: SaveDir + "/" + stackPath(stack), Text: string(text), Masked: bytes.Contains(text, []byte(masked))}, err
}
