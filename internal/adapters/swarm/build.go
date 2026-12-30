package swarm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	registrytypes "github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/discord"
	"github.com/LeoMa33/nexora/internal/registry"
)

var _ core.Builder = (*Reader)(nil)

// Draft lit les réglages d'un service, sans ses valeurs sensibles.
func (r *Reader) Draft(ctx context.Context, id string) (core.Draft, error) {
	if all, err := r.composeContainers(ctx); err != nil {
		return core.Draft{}, err
	} else if list := all[id]; list != nil {
		c, err := r.openCompose(ctx, list)
		if err != nil {
			return core.Draft{}, err
		}
		return c.Draft()
	}
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.Draft{}, core.ErrNotFound
	}
	if err != nil {
		return core.Draft{}, err
	}
	s := res.Service
	if isOwn(s.Spec.Name, s.Spec.Labels) {
		return core.Draft{}, errOwn
	}
	secrets, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return core.Draft{}, err
	}
	return draftOf(s, baseNames(secrets.Items)), nil
}

// baseNames donne le nom d'origine de chaque version de secret.
func baseNames(list []swarm.Secret) map[string]string {
	out := map[string]string{}
	for _, f := range families(list) {
		for _, m := range f.members {
			out[m.ID] = f.base
		}
	}
	return out
}

func draftOf(s swarm.Service, bases map[string]string) core.Draft {
	view := mapService(s, nil, nil, time.Now())
	plan := relaunchOf(s.Spec, false)
	d := core.Draft{
		Name: view.ShortName, Stack: view.Stack, Mode: view.Mode, Replicas: 1, Image: view.Image,
		Command: []string{}, Env: view.Env, Ports: []core.DraftPort{}, Mounts: view.Mounts, Networks: []string{},
		Secrets: []core.DraftFile{}, Configs: []core.DraftFile{}, Limits: view.Limits, Version: s.Version.Index,
	}
	if m := s.Spec.Mode.Replicated; m != nil && m.Replicas != nil {
		d.Replicas = int(*m.Replicas)
	}
	if u := s.Spec.UpdateConfig; u != nil {
		d.StartFirst = u.Order == swarm.UpdateOrderStartFirst
		d.AutoRollback = u.FailureAction == swarm.UpdateFailureActionRollback
	}
	// Sans risque pour ce service, une relance ne le coupe jamais.
	d.StartFirst = d.StartFirst || plan.Mode != core.RelaunchCut
	if e := s.Spec.EndpointSpec; e != nil {
		for _, p := range e.Ports {
			mode := string(p.PublishMode)
			if mode == "" {
				mode = "ingress"
			}
			d.Ports = append(d.Ports, core.DraftPort{Target: int(p.TargetPort), Published: int(p.PublishedPort), Protocol: string(p.Protocol), Mode: mode})
		}
	}
	for _, n := range s.Spec.TaskTemplate.Networks {
		d.Networks = append(d.Networks, n.Target)
	}
	c := s.Spec.TaskTemplate.ContainerSpec
	if c == nil {
		return d
	}
	d.Fine = fineOf(s.Spec.TaskTemplate)
	if d.CommandHidden = core.HidesSecret(c.Args); !d.CommandHidden && c.Args != nil {
		d.Command = c.Args
	}
	for _, x := range c.Secrets {
		d.Secrets = append(d.Secrets, core.DraftFile{Name: secretBase(x, bases), Path: secretPath(x)})
	}
	for _, x := range c.Configs {
		d.Configs = append(d.Configs, core.DraftFile{Name: x.ConfigName, Path: configPath(x)})
	}
	return d
}

func secretBase(x *swarm.SecretReference, bases map[string]string) string {
	if base := bases[x.SecretID]; base != "" {
		return base
	}
	return x.SecretName
}

func secretPath(x *swarm.SecretReference) string {
	if x.File == nil {
		return "/run/secrets/" + x.SecretName
	}
	return filePath("/run/secrets/", x.File.Name)
}

func configPath(x *swarm.ConfigReference) string {
	if x.File == nil {
		return "/" + x.ConfigName
	}
	return filePath("/", x.File.Name)
}

// CreateService crée le service, et avant lui ce dont il a besoin. Si Docker
// refuse le service, ce qui vient d'être créé est retiré.
func (r *Reader) CreateService(ctx context.Context, o core.DraftOrder) (core.Created, error) {
	d := o.Draft
	if err := d.Check(); err != nil {
		return core.Created{}, err
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return core.Created{}, err
	}
	if slices.ContainsFunc(list.Items, func(s swarm.Service) bool { return s.Spec.Name == d.FullName() }) {
		return core.Created{}, core.Refusal("Un service porte déjà ce nom.")
	}
	labels := map[string]string{labelManaged: "1"}
	inner := map[string]string{}
	if d.Stack != "" {
		labels[labelStack], inner[labelStack] = d.Stack, d.Stack
	}
	spec := swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: d.FullName(), Labels: labels},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{Labels: inner},
			RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionAny},
		},
		UpdateConfig: &swarm.UpdateConfig{Parallelism: 1, Monitor: 10 * time.Second},
	}
	one := uint64(1)
	switch d.Mode {
	case "replicated":
		spec.Mode.Replicated = &swarm.ReplicatedService{Replicas: &one}
	case "global":
		spec.Mode.Global = &swarm.GlobalService{}
	default:
		return core.Created{}, core.Refusal("Nexora ne crée pas encore de tâche unique.")
	}
	made := &undo{r: r}
	if err := r.fill(ctx, &spec, d, made); err != nil {
		made.run(ctx)
		return core.Created{}, err
	}
	res, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, EncodedRegistryAuth: encodeAuth(o.Auth), QueryRegistry: true})
	if err != nil {
		made.run(ctx)
		return core.Created{}, explain(err)
	}
	r.remember(ctx, spec, spec)
	return core.Created{ID: res.ID}, nil
}

// UpdateService applique les réglages d'un service et laisse intacts ceux que
// Nexora n'affiche pas.
func (r *Reader) UpdateService(ctx context.Context, id string, o core.DraftOrder) error {
	d := o.Draft
	if err := d.Check(); err != nil {
		return err
	}
	if composed, err := r.composeContainers(ctx); err != nil {
		return err
	} else if list := composed[id]; list != nil {
		return r.updateCompose(ctx, list, o)
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	s := res.Service
	switch {
	case isOwn(s.Spec.Name, s.Spec.Labels):
		return errOwn
	case s.Spec.Name != d.FullName():
		return core.Refusal("Swarm ne sait pas renommer un service.")
	case s.Version.Index != d.Version:
		return core.Refusal("Ce service a changé depuis l'ouverture de cette page. Rechargez-la pour partir de ses réglages actuels.")
	}
	old := ""
	if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
		old = c.Image
	}
	was := cloneSpec(s.Spec)
	before, _ := json.Marshal(s.Spec.TaskTemplate)
	made := &undo{r: r}
	if err := r.fill(ctx, &s.Spec, d, made); err != nil {
		made.run(ctx)
		return err
	}
	// Changer les seules répliques ne relance rien : ne pas le provoquer.
	if after, _ := json.Marshal(s.Spec.TaskTemplate); d.StartFirst && !bytes.Equal(before, after) {
		announce(&s.Spec, r.imageHealth(ctx, s.Spec))
	}
	opts := client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, EncodedRegistryAuth: encodeAuth(o.Auth)}
	if opts.EncodedRegistryAuth == "" {
		opts.RegistryAuthFrom = swarm.RegistryAuthFromSpec
	}
	if s.Spec.TaskTemplate.ContainerSpec.Image != old {
		opts.QueryRegistry = true
	}
	if _, err := r.docker.ServiceUpdate(ctx, id, opts); err != nil {
		made.run(ctx)
		return explain(err)
	}
	r.remember(ctx, was, s.Spec)
	return nil
}

// undo retient ce qu'une opération crée, pour le retirer si elle échoue.
type undo struct {
	r                         *Reader
	secrets, configs, network []string
}

func (u *undo) run(ctx context.Context) {
	// Les secrets d'abord : rien ne les utilise encore.
	for _, id := range u.secrets {
		_, _ = u.r.docker.SecretRemove(ctx, id, client.SecretRemoveOptions{})
	}
	for _, id := range u.configs {
		_, _ = u.r.docker.ConfigRemove(ctx, id, client.ConfigRemoveOptions{})
	}
	for _, id := range u.network {
		_, _ = u.r.docker.NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	}
}

// fill reporte les réglages dans la description Swarm.
func (r *Reader) fill(ctx context.Context, spec *swarm.ServiceSpec, d core.Draft, made *undo) error {
	t := &spec.TaskTemplate
	if t.ContainerSpec == nil {
		t.ContainerSpec = &swarm.ContainerSpec{}
	}
	c := t.ContainerSpec
	if tag, _, _ := strings.Cut(c.Image, "@"); tag != d.Image || d.Refresh {
		c.Image = d.Image
		if t.Placement != nil {
			t.Placement.Platforms = nil // propres à l'ancienne image
		}
	}
	if d.Refresh {
		t.ForceUpdate++ // même sans empreinte, l'image est reprise
	}
	if !d.CommandHidden && !slices.Equal(c.Args, d.Command) {
		c.Args = d.Command
	}
	env, err := mergeEnv(c.Env, d.Env)
	if err != nil {
		return err
	}
	c.Env = env
	c.Mounts = mergeMounts(c.Mounts, d.Mounts, d.Stack)
	if m := spec.Mode.Replicated; m != nil {
		n := uint64(d.Replicas)
		m.Replicas = &n
	}
	fillLimits(t, d.Limits)
	fillFine(t, d.Fine)
	fillPorts(spec, d.Ports)
	fillStrategy(spec, d)
	if err := r.fillNetworks(ctx, t, d, made); err != nil {
		return err
	}
	return r.fillFiles(ctx, c, d, made)
}

// mergeEnv garde la valeur en place des variables masquées.
func mergeEnv(old []string, env []core.EnvVar) ([]string, error) {
	kept := map[string]string{}
	for _, e := range old {
		name, _, _ := strings.Cut(e, "=")
		kept[name] = e
	}
	out := make([]string, 0, len(env))
	for _, e := range env {
		line := e.Name + "=" + e.Value
		if e.Hidden {
			var ok bool
			if line, ok = kept[e.Name]; !ok {
				return nil, core.Refusal("La variable " + e.Name + " n'a plus de valeur. Écrivez-la à nouveau.")
			}
		}
		out = append(out, line)
	}
	return out, nil
}

// mergeMounts garde les options d'un volume inchangé.
func mergeMounts(old []mount.Mount, list []core.Mount, stack string) []mount.Mount {
	var out []mount.Mount
	for _, m := range list {
		i := slices.IndexFunc(old, func(o mount.Mount) bool {
			return string(o.Type) == m.Type && o.Source == m.Source && o.Target == m.Target
		})
		if i >= 0 {
			keep := old[i]
			keep.ReadOnly = m.ReadOnly
			out = append(out, keep)
			continue
		}
		x := mount.Mount{Type: mount.Type(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}
		if m.Type == "volume" && stack != "" {
			x.VolumeOptions = &mount.VolumeOptions{Labels: map[string]string{labelStack: stack}}
		}
		out = append(out, x)
	}
	return out
}

func fillLimits(t *swarm.TaskSpec, l core.Limits) {
	if l == (core.Limits{}) && (t.Resources == nil || t.Resources.Limits == nil) {
		return
	}
	if t.Resources == nil {
		t.Resources = &swarm.ResourceRequirements{}
	}
	if t.Resources.Limits == nil {
		t.Resources.Limits = &swarm.Limit{}
	}
	t.Resources.Limits.NanoCPUs, t.Resources.Limits.MemoryBytes = int64(l.CPUs*1e9+0.5), l.MemoryBytes
}

func fillPorts(spec *swarm.ServiceSpec, ports []core.DraftPort) {
	if spec.EndpointSpec == nil {
		if len(ports) == 0 {
			return
		}
		spec.EndpointSpec = &swarm.EndpointSpec{}
	}
	old := spec.EndpointSpec.Ports
	spec.EndpointSpec.Ports = nil
	for _, p := range ports {
		x := swarm.PortConfig{
			Protocol: network.IPProtocol(p.Protocol), TargetPort: uint32(p.Target),
			PublishedPort: uint32(p.Published), PublishMode: swarm.PortConfigPublishMode(p.Mode),
		}
		for _, o := range old {
			if o.TargetPort == x.TargetPort && o.Protocol == x.Protocol {
				x.Name = o.Name
			}
		}
		spec.EndpointSpec.Ports = append(spec.EndpointSpec.Ports, x)
	}
}

func fillStrategy(spec *swarm.ServiceSpec, d core.Draft) {
	// Deux copies ne peuvent pas tenir le même port du serveur : la nouvelle
	// attendrait sans fin.
	d.StartFirst = d.StartFirst && !slices.ContainsFunc(d.Ports, func(p core.DraftPort) bool { return p.Mode == "host" })
	if spec.UpdateConfig == nil {
		if !d.StartFirst && !d.AutoRollback {
			return
		}
		spec.UpdateConfig = &swarm.UpdateConfig{Parallelism: 1}
	}
	u := spec.UpdateConfig
	if u.Order = swarm.UpdateOrderStopFirst; d.StartFirst {
		u.Order = swarm.UpdateOrderStartFirst
	}
	if d.AutoRollback {
		u.FailureAction = swarm.UpdateFailureActionRollback
	} else if u.FailureAction == swarm.UpdateFailureActionRollback {
		u.FailureAction = swarm.UpdateFailureActionPause
	}
	setOrder(spec, u.Order)
}

func (r *Reader) fillNetworks(ctx context.Context, t *swarm.TaskSpec, d core.Draft, made *undo) error {
	list, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	ids := slices.Clone(d.Networks)
	if d.NewNetwork != "" {
		id, err := r.createNetwork(ctx, core.NetworkOrder{Create: d.NewNetwork, Attachable: true})
		if err != nil {
			return err
		}
		made.network = append(made.network, id)
		ids = append(ids, id)
	}
	old := t.Networks
	t.Networks = nil
	for _, id := range ids {
		if i := slices.IndexFunc(old, func(n swarm.NetworkAttachmentConfig) bool { return n.Target == id }); i >= 0 {
			t.Networks = append(t.Networks, old[i])
			continue
		}
		if i := slices.IndexFunc(list.Items, func(n network.Summary) bool { return n.ID == id }); i >= 0 {
			n := list.Items[i]
			if isOwn(n.Name, n.Labels) || n.Ingress {
				return errOwn
			}
			if n.Scope != "swarm" {
				return core.Refusal("Un service Swarm ne peut pas rejoindre le réseau local " + n.Name + ".")
			}
		} else if !slices.Contains(made.network, id) {
			return core.Refusal("Un des réseaux choisis n'existe plus.")
		}
		x := swarm.NetworkAttachmentConfig{Target: id}
		if d.Stack != "" {
			// Comme une stack : le service répond aussi à son nom court.
			x.Aliases = []string{d.Name}
		}
		t.Networks = append(t.Networks, x)
	}
	return nil
}

func (r *Reader) fillFiles(ctx context.Context, c *swarm.ContainerSpec, d core.Draft, made *undo) error {
	if len(d.Secrets)+len(c.Secrets) > 0 {
		list, err := r.docker.SecretList(ctx, client.SecretListOptions{})
		if err != nil {
			return err
		}
		known, bases := families(list.Items), baseNames(list.Items)
		old := c.Secrets
		c.Secrets = nil
		for _, f := range d.Secrets {
			if f.Value == "" {
				if i := slices.IndexFunc(old, func(x *swarm.SecretReference) bool { return secretBase(x, bases) == f.Name && secretPath(x) == f.Path }); i >= 0 {
					c.Secrets = append(c.Secrets, old[i])
					continue
				}
			}
			ref := &swarm.SecretReference{File: &swarm.SecretReferenceFileTarget{Name: strings.TrimPrefix(f.Path, "/run/secrets/"), UID: "0", GID: "0", Mode: 0o444}}
			i := slices.IndexFunc(known, func(x family) bool { return x.base == f.Name })
			switch {
			case f.Value != "" && i >= 0:
				return core.Refusal("Un secret porte déjà le nom " + f.Name + ".")
			case f.Value != "":
				id, err := r.newSecret(ctx, f.Name, d.Stack, []byte(f.Value))
				if err != nil {
					return err
				}
				made.secrets = append(made.secrets, id)
				ref.SecretID, ref.SecretName = id, f.Name
			case i < 0:
				return core.Refusal("Le secret " + f.Name + " n'existe plus.")
			case isOwn(known[i].base, known[i].latest.Spec.Labels):
				return errOwn
			default:
				ref.SecretID, ref.SecretName = known[i].latest.ID, known[i].latest.Spec.Name
			}
			c.Secrets = append(c.Secrets, ref)
		}
	}
	if len(d.Configs)+len(c.Configs) == 0 {
		return nil
	}
	list, err := r.docker.ConfigList(ctx, client.ConfigListOptions{})
	if err != nil {
		return err
	}
	old := c.Configs
	c.Configs = nil
	for _, f := range d.Configs {
		if f.Value == "" {
			if i := slices.IndexFunc(old, func(x *swarm.ConfigReference) bool { return x.ConfigName == f.Name && configPath(x) == f.Path }); i >= 0 {
				c.Configs = append(c.Configs, old[i])
				continue
			}
		}
		ref := &swarm.ConfigReference{ConfigName: f.Name, File: &swarm.ConfigReferenceFileTarget{Name: f.Path, UID: "0", GID: "0", Mode: 0o444}}
		i := slices.IndexFunc(list.Items, func(x swarm.Config) bool { return x.Spec.Name == f.Name })
		switch {
		case f.Value != "" && i >= 0:
			return core.Refusal("Un fichier porte déjà le nom " + f.Name + ".")
		case f.Value != "":
			res, err := r.docker.ConfigCreate(ctx, client.ConfigCreateOptions{Spec: swarm.ConfigSpec{Annotations: swarm.Annotations{Name: f.Name, Labels: ownedBy(d.Stack)}, Data: []byte(f.Value)}})
			if err != nil {
				return explain(err)
			}
			made.configs = append(made.configs, res.ID)
			ref.ConfigID = res.ID
		case i < 0:
			return core.Refusal("Le fichier " + f.Name + " n'existe plus.")
		default:
			ref.ConfigID = list.Items[i].ID
		}
		c.Configs = append(c.Configs, ref)
	}
	return nil
}

func ownedBy(stack string) map[string]string {
	l := map[string]string{labelManaged: "1"}
	if stack != "" {
		l[labelStack] = stack
	}
	return l
}

func (r *Reader) newSecret(ctx context.Context, name, stack string, value []byte) (string, error) {
	res, err := r.docker.SecretCreate(ctx, client.SecretCreateOptions{Spec: swarm.SecretSpec{Annotations: swarm.Annotations{Name: name, Labels: ownedBy(stack)}, Data: value}})
	if err != nil {
		return "", explain(err)
	}
	return res.ID, nil
}

func (r *Reader) CreateSecret(ctx context.Context, o core.SealedOrder) (core.Created, error) {
	if !core.ValidSealedName(o.Name) {
		return core.Created{}, core.Refusal("Le nom d'un secret contient des lettres sans accent, des chiffres, des tirets et des points.")
	}
	if core.Reserved(o.Name) || core.Reserved(o.Stack) {
		return core.Created{}, core.Refusal("Ce nom est réservé à Nexora.")
	}
	r.secrets.mu.Lock()
	defer r.secrets.mu.Unlock()
	switch _, err := r.find(ctx, o.Name); {
	case err == nil:
		return core.Created{}, core.Refusal("Un secret porte déjà ce nom.")
	case !errors.Is(err, core.ErrNotFound):
		return core.Created{}, err
	}
	id, err := r.newSecret(ctx, o.Name, o.Stack, o.Value)
	return core.Created{ID: id}, err
}

func encodeAuth(a *core.RegistryAuth) string {
	if a == nil {
		return ""
	}
	server := a.Host
	if server == registry.Hub {
		server = "https://index.docker.io/v1/"
	}
	b, _ := json.Marshal(registrytypes.AuthConfig{Username: a.Username, Password: a.Password, ServerAddress: server})
	return base64.URLEncoding.EncodeToString(b)
}

// explain rend lisible un refus de Docker, comme un port déjà pris.
func explain(err error) error {
	if !errdefs.IsInvalidArgument(err) && !errdefs.IsConflict(err) && !errdefs.IsAlreadyExists(err) && !errdefs.IsNotFound(err) {
		return err
	}
	text := err.Error()
	if i := strings.LastIndex(text, "desc = "); i >= 0 {
		text = text[i+len("desc = "):]
	}
	return core.Refusal("Docker a refusé : " + strings.TrimPrefix(text, "Error response from daemon: "))
}

// ImageVersions interroge le registre d'une image.
func (r *Reader) ImageVersions(ctx context.Context, q core.ImageQuery) (core.Versions, error) {
	none := core.Versions{Versions: []string{}}
	if _, err := registry.HostOf(q.Image); err != nil {
		return none, err
	}
	var a registry.Answer
	if err := r.outside(ctx, "versions", 40*time.Second, q, &a); err != nil {
		return none, err
	}
	if a.Refused != "" {
		return none, core.Refusal(a.Refused)
	}
	return a.Versions, nil
}

// AskShelf interroge un registre enregistré.
func (r *Reader) AskShelf(ctx context.Context, q core.ShelfQuery) (core.ShelfAnswer, error) {
	var a core.ShelfAnswer
	if err := r.outside(ctx, "registry", core.ShelfWait, q, &a); err != nil {
		return a, err
	}
	if a.Refused != "" {
		return a, core.Refusal(a.Refused)
	}
	return a, nil
}

// AskCharts lit un dépôt Helm.
func (r *Reader) AskCharts(ctx context.Context, q core.ChartQuery) (core.ChartShelf, error) {
	if err := q.Check(); err != nil {
		return core.ChartShelf{}, err
	}
	var a core.ChartShelf
	if err := r.outside(ctx, "charts", core.ChartWait, q, &a); err != nil {
		return a, err
	}
	if a.Error != "" {
		return a, core.Refusal(a.Error)
	}
	return a, nil
}

// Post publie des messages sur Discord, et nulle part ailleurs.
func (r *Reader) Post(ctx context.Context, p core.Post) (core.Posted, error) {
	if !discord.Valid(p.Webhook) {
		return core.Posted{}, core.Refusal("Cette adresse n'est pas celle d'un webhook Discord.")
	}
	var a core.Posted
	err := r.outside(ctx, "discord", 40*time.Second, p, &a)
	return a, err
}

func (r *Reader) Beat(ctx context.Context, b core.Beat) (core.Beaten, error) {
	var a core.Beaten
	err := r.outside(ctx, "pulse", 40*time.Second, b, &a)
	return a, err
}

// AskGit lit des dépôts Git et les registres de leurs images.
func (r *Reader) AskGit(ctx context.Context, q []core.GitQuery) ([]core.GitAnswer, error) {
	var a []core.GitAnswer
	err := r.outside(ctx, "git", time.Minute, q, &a)
	return a, err
}

// outside confie une demande à un conteneur jetable qui a accès à Internet :
// l'agent, qui commande Docker, n'y a lui-même aucun accès.
func (r *Reader) outside(ctx context.Context, role string, wait time.Duration, question, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	image, err := r.ownImage(ctx)
	if err != nil {
		return err
	}
	pids := int64(50)
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: image, Cmd: []string{role}, User: "10001:10001",
			OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
			Labels: map[string]string{labelStack: ownStack},
		},
		HostConfig: &container.HostConfig{
			ReadonlyRootfs: true, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"},
			LogConfig: container.LogConfig{Type: "none"},
			Resources: container.Resources{Memory: 96 << 20, PidsLimit: &pids},
		},
	})
	if err != nil {
		return fmt.Errorf("préparer un conteneur (%s) : %w", role, err)
	}
	defer func() {
		_, err := r.docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true})
		if err != nil {
			slog.Warn("retirer un conteneur jetable", "erreur", err)
		}
	}()
	io, err := r.docker.ContainerAttach(ctx, made.ID, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return err
	}
	defer io.Close()
	stop := context.AfterFunc(ctx, io.Close)
	defer stop()
	if _, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		return err
	}
	// Les identifiants passent par l'entrée du conteneur : ni ses variables ni
	// ses logs n'en gardent trace.
	if err := json.NewEncoder(io.Conn).Encode(question); err != nil {
		return err
	}
	var out, problems bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &problems, io.Reader); err != nil {
		return err
	}
	if err := json.Unmarshal(out.Bytes(), answer); err != nil {
		return fmt.Errorf("lire la réponse (%s) : %w (%s)", role, err, strings.TrimSpace(problems.String()))
	}
	return nil
}
