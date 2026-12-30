package swarm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	memoryFile   = "services.json"
	memoryBackup = "services.precedent.json"
)

var _ core.Keeper = (*Reader)(nil)

// change est un réglage touché par Nexora, avant et après. Une valeur nulle
// veut dire « absent ».
type change struct {
	Before json.RawMessage `json:"avant,omitempty"`
	After  json.RawMessage `json:"apres,omitempty"`
}

// record retient ce que Nexora a fait à un service. Il porte son nom et non
// son identifiant, qui change quand le service est recréé.
type record struct {
	Name    string            `json:"nom"`
	Stack   string            `json:"stack"`
	Compose bool              `json:"compose,omitempty"`
	At      time.Time         `json:"date"`
	Changes map[string]change `json:"changements"`
	// Spec est la dernière description Swarm connue, pour recréer le service.
	Spec     *swarm.ServiceSpec `json:"description,omitempty"`
	Networks map[string]string  `json:"reseaux,omitempty"`
	Secrets  map[string]string  `json:"secrets,omitempty"`
	// Releases garde les images utilisées : Swarm ne retient que la précédente.
	Releases []release `json:"versions,omitempty"`
}

type release struct {
	Image string    `json:"image"` // avec son empreinte
	At    time.Time `json:"date"`
}

const releasesMax = 10

func (c *record) key() string { return recordKey(c.Name, c.Compose) }

func recordKey(name string, compose bool) string {
	if compose {
		return "compose/" + name
	}
	return "swarm/" + name
}

type memory struct {
	mu     sync.Mutex
	disk   disk
	list   map[string]*record
	loaded bool
	dirty  bool
	last   []byte            // dernier contenu écrit
	files  map[string]string // dernier fichier écrit, par stack
	kick   chan struct{}
	// io évite qu'une copie en cours réécrive ce qu'un effacement vient d'ôter.
	io    sync.Mutex
	scrub bool // réécrire aussi la copie précédente
}

func newMemory(d disk) *memory {
	return &memory{disk: d, list: map[string]*record{}, files: map[string]string{}, kick: make(chan struct{}, 1)}
}

func (m *memory) touch() {
	m.dirty = true
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// load reprend ce qui est sur le disque. Ce qui a été retenu depuis le
// démarrage passe avant.
func (m *memory) load(ctx context.Context) error {
	var list map[string]*record
	var data []byte
	for _, name := range []string{memoryFile, memoryBackup} {
		b, err := m.disk.read(ctx, name)
		if err != nil {
			return err
		}
		if b == nil {
			continue
		}
		if err := json.Unmarshal(b, &list); err != nil {
			slog.Error("copie des réglages illisible, la précédente est utilisée", "fichier", name, "erreur", err)
			list = nil
			continue
		}
		data = b
		break
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, c := range list {
		if c != nil && m.list[k] == nil {
			m.list[k] = c
		}
	}
	m.last, m.loaded = data, true
	return nil
}

func (m *memory) save(ctx context.Context) error {
	m.mu.Lock()
	if !m.loaded || !m.dirty {
		m.mu.Unlock()
		return nil
	}
	data, err := json.Marshal(m.list)
	last, scrub := m.last, m.scrub
	if scrub {
		last = data
	}
	m.dirty = false
	m.mu.Unlock()
	if err == nil {
		files := map[string][]byte{memoryFile: data}
		if last != nil {
			files[memoryBackup] = last
		}
		err = m.disk.write(ctx, files)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.dirty = true
		return err
	}
	m.last = data
	if scrub {
		m.scrub = false
	}
	return nil
}

// purge efface un service de tout ce que Nexora garde sur le serveur. Le
// souvenir part en dernier : un échec laisse de quoi recommencer.
func (m *memory) purge(ctx context.Context, c record) error {
	m.io.Lock()
	defer m.io.Unlock()
	m.mu.Lock()
	loaded := m.loaded
	m.mu.Unlock()
	if !loaded {
		if err := m.load(ctx); err != nil {
			return err
		}
	}
	if !c.Compose && safeStack.MatchString(c.Stack) {
		short := cmp.Or(strings.TrimPrefix(c.Name, c.Stack+"_"), c.Name)
		if err := m.disk.scrub(ctx, c.Stack, short); err != nil {
			return err
		}
	}
	m.forget(c.key(), nil)
	m.mu.Lock()
	delete(m.files, c.Stack) // relire le fichier avant de le comparer
	m.scrub, m.dirty = true, true
	m.mu.Unlock()
	return m.save(ctx)
}

// note ajoute au souvenir d'un service la différence entre deux états.
func (m *memory) note(c record, before, after facets) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.list[c.key()]
	c.At, c.Changes = time.Now(), map[string]change{}
	if old != nil {
		maps.Copy(c.Changes, old.Changes)
		c.Releases = old.Releases
	}
	for _, k := range keysOf(before, after) {
		if string(before[k]) == string(after[k]) {
			continue
		}
		x, known := c.Changes[k]
		if !known {
			x.Before = before[k]
		}
		if x.After = after[k]; string(x.Before) == string(x.After) {
			delete(c.Changes, k) // revenu au point de départ
			continue
		}
		c.Changes[k] = x
	}
	m.list[c.key()] = &c
	m.touch()
}

func keysOf(a, b facets) []string {
	all := maps.Clone(a)
	if all == nil {
		all = facets{}
	}
	maps.Copy(all, b)
	return slices.Sorted(maps.Keys(all))
}

// lost compare le souvenir à l'état actuel.
func (m *memory) lost(key string, now func() facets) []core.Lost {
	out := []core.Lost{}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.list[key]
	if c == nil || len(c.Changes) == 0 {
		return out
	}
	have := now()
	for _, k := range slices.Sorted(maps.Keys(c.Changes)) {
		x := c.Changes[k]
		if same(k, x.After, have[k]) {
			continue
		}
		kind, name, _ := strings.Cut(k, "/")
		l := core.Lost{Key: k, Kind: kind, Name: name, Drop: x.After == nil, Conflict: !same(k, x.Before, have[k])}
		if kind == "port" {
			l.Name = portName(name)
		}
		var masked bool
		l.Value, l.Hidden = describe(k, x.After)
		l.Now, masked = describe(k, have[k])
		if l.Hidden = l.Hidden || masked; l.Hidden {
			l.Value, l.Now = "", ""
		}
		out = append(out, l)
	}
	return out
}

func portName(name string) string {
	p := strings.Split(name, "/")
	if len(p) != 3 {
		return name
	}
	return p[2] + " vers " + p[0] + "/" + p[1]
}

// forget oublie des réglages, ou tout le service si keys est nul.
func (m *memory) forget(key string, keys []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.list[key]
	if c == nil {
		return
	}
	if keys == nil {
		delete(m.list, key)
	} else {
		next := *c
		next.Changes = maps.Clone(c.Changes)
		for _, k := range keys {
			delete(next.Changes, k)
		}
		m.list[key] = &next
	}
	m.touch()
}

// releases retient l'image d'un service si elle est nouvelle, et rend les
// versions connues, la plus récente d'abord.
func (m *memory) releases(name, stack, image string, at time.Time) []core.Release {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []core.Release{}
	// Avant la première lecture du disque, écrire effacerait l'historique.
	if !m.loaded || image == "" {
		return out
	}
	key := recordKey(name, false)
	next := record{Name: name, Stack: stack, At: at}
	if c := m.list[key]; c != nil {
		next = *c
	}
	if len(next.Releases) == 0 || next.Releases[0].Image != image {
		tag, _, _ := strings.Cut(image, "@")
		// Sans empreinte, rien ne distingue une ancienne entrée de celle-ci.
		rest := slices.DeleteFunc(slices.Clone(next.Releases), func(x release) bool { return x.Image == image || x.Image == tag })
		rest = slices.Insert(rest, 0, release{Image: image, At: at})
		next.Releases = rest[:min(len(rest), releasesMax)]
		m.list[key] = &next
		m.touch()
	}
	for _, x := range next.Releases {
		img, digest, _ := strings.Cut(x.Image, "@")
		out = append(out, core.Release{Image: img, Digest: digest, At: x.At})
	}
	return out
}

func (m *memory) get(key string) (record, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.list[key]; c != nil {
		return *c, true
	}
	return record{}, false
}

// absent liste les services retenus qui n'existent plus.
func (m *memory) absent(services []swarm.Service) []core.Absent {
	out := []core.Absent{}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(m.list)) {
		c := m.list[k]
		if c.Spec == nil || slices.ContainsFunc(services, func(s swarm.Service) bool { return s.Spec.Name == c.Name }) {
			continue
		}
		a := core.Absent{Name: c.Name, Stack: c.Stack, At: c.At}
		if x := c.Spec.TaskTemplate.ContainerSpec; x != nil {
			a.Image, _, _ = strings.Cut(x.Image, "@")
		}
		out = append(out, a)
	}
	return out
}

func cloneSpec(s swarm.ServiceSpec) swarm.ServiceSpec {
	var out swarm.ServiceSpec
	b, _ := json.Marshal(s)
	_ = json.Unmarshal(b, &out)
	return out
}

func (r *Reader) names(ctx context.Context) (names, error) {
	n := names{networks: map[string]string{}}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return n, err
	}
	for _, x := range networks.Items {
		n.networks[x.ID] = x.Name
	}
	secrets, err := r.docker.SecretList(ctx, client.SecretListOptions{})
	n.secrets = baseNames(secrets.Items)
	return n, err
}

// remember retient ce qu'une opération de Nexora vient de changer.
func (r *Reader) remember(ctx context.Context, before, after swarm.ServiceSpec) {
	n, err := r.names(ctx)
	if err != nil {
		slog.Error("retenir les réglages d'un service", "service", after.Name, "erreur", err)
		return
	}
	spec := cloneSpec(after)
	c := record{Name: after.Name, Stack: after.Labels[labelStack], Spec: &spec, Networks: map[string]string{}, Secrets: map[string]string{}}
	for _, x := range after.TaskTemplate.Networks {
		c.Networks[x.Target] = n.networks[x.Target]
	}
	if x := after.TaskTemplate.ContainerSpec; x != nil {
		for _, s := range x.Secrets {
			c.Secrets[s.SecretID] = secretBase(s, n.secrets)
		}
	}
	r.memory.note(c, facetsOf(before, n), facetsOf(after, n))
}

// forgetJoin oublie l'entrée dans un réseau que Swarm a annulée de lui-même.
func (r *Reader) forgetJoin(ctx context.Context, now swarm.ServiceSpec, net network.Network) {
	c, ok := r.memory.get(recordKey(now.Name, false))
	x, noted := c.Changes[inNetwork+net.Name]
	if !ok || !noted || x.Before != nil || x.After == nil {
		return
	}
	var aliases []string
	_ = json.Unmarshal(x.After, &aliases)
	joined := cloneSpec(now)
	joined.TaskTemplate.Networks = append(joined.TaskTemplate.Networks, swarm.NetworkAttachmentConfig{Target: net.ID, Aliases: aliases})
	r.remember(ctx, joined, now)
}

// rememberNetwork fait de même pour un service Compose, dont Nexora ne change
// que les réseaux.
func (r *Reader) rememberNetwork(list []container.Summary, net string, aliases []string, joined bool) {
	l := list[0].Labels
	c := record{Name: l[labelProject] + "_" + l[labelComposed], Stack: l[labelProject], Compose: true}
	with := facets{inNetwork + net: raw(append([]string{}, aliases...))}
	if joined {
		r.memory.note(c, nil, with)
	} else {
		r.memory.note(c, with, nil)
	}
}

// composeFacets ne compare que la présence d'un réseau.
func composeFacets(c record, networks []string) facets {
	out := facets{}
	for _, name := range networks {
		x := c.Changes[inNetwork+name]
		if out[inNetwork+name] = x.After; x.After == nil {
			out[inNetwork+name] = raw([]string{})
		}
	}
	return out
}

func (r *Reader) finder(ctx context.Context, stack string) finder {
	return finder{
		network: func(name string) (string, error) {
			if name == "host" || name == "none" {
				return name, nil
			}
			list, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
			if err != nil {
				return "", err
			}
			if i := slices.IndexFunc(list.Items, func(n network.Summary) bool { return n.Name == name && n.Scope == "swarm" }); i >= 0 {
				return list.Items[i].ID, nil
			}
			labels := map[string]string{labelManaged: "1"}
			if stack != "" && strings.HasPrefix(name, stack+"_") {
				labels = map[string]string{labelStack: stack} // la stack doit le reconnaître
			}
			res, err := r.docker.NetworkCreate(ctx, name, client.NetworkCreateOptions{Driver: "overlay", Attachable: true, Labels: labels})
			if err != nil {
				return "", explain(err)
			}
			return res.ID, nil
		},
		secret: func(name string) (string, string, error) {
			f, err := r.find(ctx, name)
			if errors.Is(err, core.ErrNotFound) {
				return "", "", core.Refusal("Le secret " + name + " n'existe plus. Créez-le à nouveau avant de continuer.")
			}
			return f.latest.ID, f.latest.Spec.Name, err
		},
		config: func(name string) (string, error) {
			list, err := r.docker.ConfigList(ctx, client.ConfigListOptions{})
			if err != nil {
				return "", err
			}
			if i := slices.IndexFunc(list.Items, func(c swarm.Config) bool { return c.Spec.Name == name }); i >= 0 {
				return list.Items[i].ID, nil
			}
			return "", core.Refusal("Le fichier " + name + " n'existe plus. Créez-le à nouveau avant de continuer.")
		},
	}
}

// Restore remet les réglages choisis, et oublie ceux qui manquent sans avoir
// été choisis.
func (r *Reader) Restore(ctx context.Context, id string, o core.RestoreOrder) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return err
	}
	if list := composed[id]; list != nil {
		return r.restoreCompose(ctx, list, o.Keys)
	}
	n, err := r.names(ctx)
	if err != nil {
		return err
	}
	var key string
	var skipped []string
	err = r.update(ctx, id, func(s *swarm.Service) (bool, error) {
		key = recordKey(s.Spec.Name, false)
		c, ok := r.memory.get(key)
		if !ok {
			return false, core.Refusal("Nexora n'a plus de réglage à remettre sur ce service.")
		}
		find, changed := r.finder(ctx, c.Stack), false
		skipped = []string{}
		for _, l := range r.memory.lost(key, func() facets { return facetsOf(s.Spec, n) }) {
			if !slices.Contains(o.Keys, l.Key) {
				skipped = append(skipped, l.Key)
				continue
			}
			if err := put(&s.Spec, l.Key, c.Changes[l.Key].After, n, find); err != nil {
				return false, err
			}
			changed = true
		}
		if changed {
			r.soften(ctx, s, o.Overlap)
		}
		return changed, nil
	})
	if err != nil {
		return explain(err)
	}
	r.memory.forget(key, append([]string{}, skipped...))
	return nil
}

func (r *Reader) restoreCompose(ctx context.Context, list []container.Summary, keys []string) error {
	name := list[0].Labels[labelProject] + "_" + list[0].Labels[labelComposed]
	key := recordKey(name, true)
	c, ok := r.memory.get(key)
	if !ok {
		return core.Refusal("Nexora n'a plus de réglage à remettre sur ce service.")
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	skipped := []string{}
	for _, k := range slices.Sorted(maps.Keys(c.Changes)) {
		if !slices.Contains(keys, k) {
			skipped = append(skipped, k)
			continue
		}
		net := strings.TrimPrefix(k, inNetwork)
		i := slices.IndexFunc(networks.Items, func(n network.Summary) bool { return n.Name == net })
		x := c.Changes[k]
		if x.After == nil {
			if i >= 0 {
				if err := r.disconnect(ctx, networks.Items[i].Network, list); err != nil {
					return err
				}
			}
			continue
		}
		if i < 0 {
			return core.Refusal("Le réseau " + net + " n'existe plus. Créez-le à nouveau avant de continuer.")
		}
		var aliases []string
		_ = json.Unmarshal(x.After, &aliases)
		if err := r.connect(ctx, networks.Items[i].Network, list, aliases); err != nil {
			return err
		}
	}
	// Ne pas oublier un réglage toujours en place.
	have := composeFacets(c, summaryNetworks(list[0]))
	skipped = slices.DeleteFunc(skipped, func(k string) bool { return same(k, c.Changes[k].After, have[k]) })
	r.memory.forget(key, skipped)
	return nil
}

func summaryNetworks(c container.Summary) []string {
	if c.NetworkSettings == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(c.NetworkSettings.Networks))
}

// resolve remplace les noms d'une description par les identifiants actuels.
func resolve(spec *swarm.ServiceSpec, n names, find finder) error {
	var err error
	for i, x := range spec.TaskTemplate.Networks {
		if spec.TaskTemplate.Networks[i].Target, err = find.network(cmp.Or(n.networks[x.Target], x.Target)); err != nil {
			return err
		}
	}
	if x := spec.TaskTemplate.ContainerSpec; x != nil {
		for _, s := range x.Secrets {
			if s.SecretID, s.SecretName, err = find.secret(cmp.Or(n.secrets[s.SecretID], s.SecretName)); err != nil {
				return err
			}
		}
		for _, s := range x.Configs {
			if s.ConfigID, err = find.config(s.ConfigName); err != nil {
				return err
			}
		}
	}
	return nil
}

// Recreate remet en place un service disparu, avec ses derniers réglages.
func (r *Reader) Recreate(ctx context.Context, name string, auth *core.RegistryAuth) (core.Created, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	c, ok := r.memory.get(recordKey(name, false))
	if !ok || c.Spec == nil {
		return core.Created{}, core.ErrNotFound
	}
	if isOwn(c.Name, c.Spec.Labels) {
		return core.Created{}, errOwn
	}
	spec, find := cloneSpec(*c.Spec), r.finder(ctx, c.Stack)
	if err := resolve(&spec, names{networks: c.Networks, secrets: c.Secrets}, find); err != nil {
		return core.Created{}, err
	}
	res, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, EncodedRegistryAuth: encodeAuth(auth)})
	if err != nil {
		return core.Created{}, explain(err)
	}
	return core.Created{ID: res.ID}, nil
}

func (r *Reader) Forget(ctx context.Context, name string) error {
	c, ok := r.memory.get(recordKey(name, false))
	if !ok {
		return core.ErrNotFound
	}
	return r.memory.purge(ctx, c)
}

// Keep écrit sur le serveur les réglages retenus et un fichier par stack.
func (r *Reader) Keep(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	quiet := map[string]bool{}
	for {
		err := r.keep(ctx)
		if err != nil && ctx.Err() == nil && !quiet[err.Error()] {
			quiet[err.Error()] = true // une fois suffit : la suite réessaie
			slog.Error("garder une copie des réglages", "dossier", SaveDir, "erreur", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.memory.kick:
		}
	}
}

func (r *Reader) keep(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r.memory.io.Lock()
	defer r.memory.io.Unlock()
	r.memory.mu.Lock()
	loaded := r.memory.loaded
	r.memory.mu.Unlock()
	if !loaded {
		if err := r.memory.load(ctx); err != nil {
			return fmt.Errorf("lire la copie : %w", err)
		}
	}
	if err := r.memory.save(ctx); err != nil {
		return fmt.Errorf("écrire la copie : %w", err)
	}
	return r.saveStacks(ctx)
}
