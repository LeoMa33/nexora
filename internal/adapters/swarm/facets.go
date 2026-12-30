package swarm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

// Un service est découpé en réglages indépendants, chacun sous une clé comme
// « env/DB_HOST ». Remettre un réglage ne touche ainsi pas aux autres. Réseaux,
// secrets et fichiers y sont nommés : leurs identifiants changent s'ils sont recréés.
type facets map[string]json.RawMessage

const (
	keyImage, keyCommand, keyReplicas, keyLimits          = "image", "command", "replicas", "limits"
	inEnv, inMount, inNetwork, inSecret, inConfig, inPort = "env/", "mount/", "network/", "secret/", "config/", "port/"
	inFine                                                = "fine/"
)

type (
	secretFacet struct {
		Name string
		File *swarm.SecretReferenceFileTarget
	}
	configFacet struct {
		Name string
		File *swarm.ConfigReferenceFileTarget
	}
)

// names traduit les identifiants de Docker.
type names struct {
	networks map[string]string // identifiant → nom
	secrets  map[string]string // identifiant → nom d'origine, sans version
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func facetsOf(spec swarm.ServiceSpec, n names) facets {
	out := facets{}
	if m := spec.Mode.Replicated; m != nil {
		count := replicas(spec)
		// Un service arrêté depuis Nexora garde son nombre de répliques.
		if kept, err := strconv.ParseUint(spec.Labels[labelReplicas], 10, 32); err == nil && count == 0 {
			count = kept
		}
		out[keyReplicas] = raw(count)
	}
	if e := spec.EndpointSpec; e != nil {
		for _, p := range e.Ports {
			mode := p.PublishMode
			if mode == "" {
				mode = swarm.PortConfigPublishModeIngress
			}
			out[fmt.Sprintf("%s%d/%s/%d", inPort, p.TargetPort, p.Protocol, p.PublishedPort)] = raw(mode)
		}
	}
	t := spec.TaskTemplate
	for _, x := range t.Networks {
		name := n.networks[x.Target]
		if name == "" {
			name = x.Target
		}
		out[inNetwork+name] = raw(append([]string{}, slices.Sorted(slices.Values(x.Aliases))...))
	}
	limits := core.Limits{}
	if t.Resources != nil && t.Resources.Limits != nil {
		limits = core.Limits{CPUs: float64(t.Resources.Limits.NanoCPUs) / 1e9, MemoryBytes: t.Resources.Limits.MemoryBytes}
	}
	out[keyLimits] = raw(limits)
	for name, v := range fineFacets(t) {
		out[inFine+name] = v
	}
	c := t.ContainerSpec
	if c == nil {
		return out
	}
	tag, _, _ := strings.Cut(c.Image, "@")
	out[keyImage] = raw(tag)
	if len(c.Args) > 0 {
		out[keyCommand] = raw(c.Args)
	}
	for _, e := range c.Env {
		name, value, _ := strings.Cut(e, "=")
		out[inEnv+name] = raw(value)
	}
	for _, m := range c.Mounts {
		out[inMount+m.Target] = raw(m)
	}
	for _, x := range c.Secrets {
		out[inSecret+secretPath(x)] = raw(secretFacet{secretBase(x, n.secrets), x.File})
	}
	for _, x := range c.Configs {
		out[inConfig+configPath(x)] = raw(configFacet{x.ConfigName, x.File})
	}
	return out
}

// same compare deux réglages. Un réseau rejoint avec plus de noms convient.
func same(key string, wanted, now json.RawMessage) bool {
	if bytes.Equal(wanted, now) {
		return true
	}
	if !strings.HasPrefix(key, inNetwork) || wanted == nil || now == nil {
		return false
	}
	var want, have []string
	_, _ = json.Unmarshal(wanted, &want), json.Unmarshal(now, &have)
	return !slices.ContainsFunc(want, func(a string) bool { return !slices.Contains(have, a) })
}

// finder retrouve par son nom ce qu'un réglage désigne.
type finder struct {
	network func(name string) (string, error)
	secret  func(name string) (id, current string, err error)
	config  func(name string) (string, error)
}

// put remet un réglage. Une valeur nulle le retire.
func put(spec *swarm.ServiceSpec, key string, value json.RawMessage, n names, find finder) error {
	t := &spec.TaskTemplate
	if t.ContainerSpec == nil {
		t.ContainerSpec = &swarm.ContainerSpec{}
	}
	c := t.ContainerSpec
	kind, name, _ := strings.Cut(key, "/")
	drop := value == nil
	var err error
	read := func(into any) {
		if !drop && err == nil {
			err = json.Unmarshal(value, into)
		}
	}
	switch kind + "/" {
	case keyImage + "/":
		read(&c.Image)
		if t.Placement != nil {
			t.Placement.Platforms = nil
		}
	case keyCommand + "/":
		c.Args = nil
		read(&c.Args)
	case keyReplicas + "/":
		var count uint64
		read(&count)
		if spec.Mode.Replicated != nil && !drop {
			// Un service arrêté le reste : il retrouvera ce nombre au démarrage.
			if replicas(*spec) == 0 && spec.Labels[labelReplicas] != "" {
				spec.Labels[labelReplicas] = strconv.FormatUint(count, 10)
			} else {
				spec.Mode.Replicated.Replicas = &count
			}
		}
	case keyLimits + "/":
		var l core.Limits
		read(&l)
		fillLimits(t, l)
	case inFine:
		if !drop {
			err = putFine(t, name, value)
		}
	case inEnv:
		var v string
		read(&v)
		i := slices.IndexFunc(c.Env, func(e string) bool { x, _, _ := strings.Cut(e, "="); return x == name })
		c.Env = set(c.Env, i, drop, name+"="+v)
	case inMount:
		var m mount.Mount
		read(&m)
		c.Mounts = set(c.Mounts, slices.IndexFunc(c.Mounts, func(x mount.Mount) bool { return x.Target == name }), drop, m)
	case inPort:
		if spec.EndpointSpec == nil {
			spec.EndpointSpec = &swarm.EndpointSpec{}
		}
		p := swarm.PortConfig{}
		read(&p.PublishMode)
		part := strings.Split(name, "/")
		if len(part) != 3 {
			return fmt.Errorf("port illisible : %q", key)
		}
		target, _ := strconv.ParseUint(part[0], 10, 16)
		published, _ := strconv.ParseUint(part[2], 10, 16)
		p.TargetPort, p.PublishedPort, p.Protocol = uint32(target), uint32(published), network.IPProtocol(part[1])
		e := spec.EndpointSpec
		e.Ports = set(e.Ports, slices.IndexFunc(e.Ports, func(x swarm.PortConfig) bool {
			return x.TargetPort == p.TargetPort && x.PublishedPort == p.PublishedPort && x.Protocol == p.Protocol
		}), drop, p)
	case inNetwork:
		x := swarm.NetworkAttachmentConfig{}
		read(&x.Aliases)
		i := slices.IndexFunc(t.Networks, func(o swarm.NetworkAttachmentConfig) bool { return o.Target == name || n.networks[o.Target] == name })
		if !drop && err == nil {
			x.Target, err = find.network(name)
		}
		t.Networks = set(t.Networks, i, drop, x)
	case inSecret:
		var f secretFacet
		read(&f)
		x := &swarm.SecretReference{File: f.File}
		if !drop && err == nil {
			x.SecretID, x.SecretName, err = find.secret(f.Name)
		}
		c.Secrets = set(c.Secrets, slices.IndexFunc(c.Secrets, func(o *swarm.SecretReference) bool { return secretPath(o) == name }), drop, x)
	case inConfig:
		var f configFacet
		read(&f)
		x := &swarm.ConfigReference{ConfigName: f.Name, File: f.File}
		if !drop && err == nil {
			x.ConfigID, err = find.config(f.Name)
		}
		c.Configs = set(c.Configs, slices.IndexFunc(c.Configs, func(o *swarm.ConfigReference) bool { return configPath(o) == name }), drop, x)
	default:
		return fmt.Errorf("réglage inconnu : %q", key)
	}
	return err
}

func set[T any](list []T, i int, drop bool, v T) []T {
	switch {
	case drop && i < 0:
		return list
	case drop:
		return slices.Delete(slices.Clone(list), i, i+1)
	case i < 0:
		return append(slices.Clone(list), v)
	}
	list = slices.Clone(list)
	list[i] = v
	return list
}

// describe rend un réglage lisible, sans jamais montrer de valeur sensible.
func describe(key string, v json.RawMessage) (text string, hidden bool) {
	if v == nil {
		return "", false
	}
	kind, name, _ := strings.Cut(key, "/")
	str := func() (s string) { _ = json.Unmarshal(v, &s); return }
	switch kind {
	case "env":
		e := core.ParseEnv(name + "=" + str())
		return e.Value, e.Hidden
	case keyCommand:
		var args []string
		_ = json.Unmarshal(v, &args)
		if core.HidesSecret(args) {
			return "", true
		}
		return strings.Join(args, " "), false
	case "mount":
		var m mount.Mount
		_ = json.Unmarshal(v, &m)
		return m.Source, false
	case "secret", "config":
		var f struct{ Name string }
		_ = json.Unmarshal(v, &f)
		return f.Name, false
	case "network":
		return "relié", false
	case keyLimits:
		var l core.Limits
		_ = json.Unmarshal(v, &l)
		var parts []string
		if l.CPUs > 0 {
			parts = append(parts, strconv.FormatFloat(l.CPUs, 'f', -1, 64)+" cœur")
		}
		if l.MemoryBytes > 0 {
			parts = append(parts, strconv.FormatInt(l.MemoryBytes>>20, 10)+" Mio")
		}
		if len(parts) == 0 {
			return "aucune", false
		}
		return strings.Join(parts, ", "), false
	case keyReplicas:
		return string(v), false
	case "fine":
		return describeFine(name, v)
	}
	return str(), false
}
