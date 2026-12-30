package composefile

import (
	"crypto/sha256"
	"encoding/binary"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	units "github.com/docker/go-units"
	"github.com/mattn/go-shellwords"
	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

// Project désigne un service et les fichiers qui le décrivent.
type Project struct {
	Name    string
	Service string
	Dir     string // les chemins relatifs partent d'ici
	Files   []core.SourceFile
}

var (
	simplePort = regexp.MustCompile(`^(?:(\d{1,5}):)?(\d{1,5})(?:/(tcp|udp|sctp))?$`)
	reference  = regexp.MustCompile(`^\$(\{[A-Za-z_]\w*\}|[A-Za-z_]\w*)$`)
)

// Sum change avec le moindre caractère. Elle tient dans un nombre JavaScript.
func (p Project) Sum() uint64 {
	h := sha256.New()
	for _, f := range p.Files {
		h.Write([]byte(f.Path + "\x00" + f.Text + "\x00"))
	}
	return binary.BigEndian.Uint64(append([]byte{0, 0}, h.Sum(nil)[:6]...))
}

// place retrouve le fichier et le bloc du service.
func (p Project) place() (at int, svc *yaml.Node, err error) {
	at = -1
	for i, f := range p.Files {
		root, err := parse(f.Text)
		if err != nil {
			return 0, nil, core.Refusal("Le fichier " + f.Path + " n'est pas lisible. Corrigez-le d'abord.")
		}
		_, services, _ := entry(root, "services")
		_, found, _ := entry(services, p.Service)
		if found == nil {
			continue
		}
		if at >= 0 {
			return 0, nil, core.Refusal("Ce service est décrit dans plusieurs fichiers à la fois. Nexora ne peut pas choisir lequel modifier.")
		}
		at, svc = i, found
	}
	switch {
	case at < 0:
		return 0, nil, core.Refusal("Ce service n'est plus dans son fichier Compose, ou vient d'un fichier inclus. Nexora ne le modifie pas.")
	case svc.Kind != yaml.MappingNode || svc.Style&yaml.FlowStyle != 0 || svc.Anchor != "" && len(svc.Content) == 0:
		return 0, nil, core.Refusal("La forme de ce service dans son fichier ne permet pas de le modifier d'ici.")
	}
	if _, x, _ := entry(svc, "extends"); x != nil {
		return 0, nil, core.Refusal("Ce service reprend les réglages d'un autre (extends). Modifiez son fichier directement.")
	}
	return at, svc, nil
}

func parse(text string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode}, nil
	}
	return doc.Content[0], nil
}

// entry trouve une clé. shared est vrai si sa valeur vient d'un bloc partagé
// avec d'autres.
func entry(m *yaml.Node, key string) (name, value *yaml.Node, shared bool) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil, false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			if v := m.Content[i+1]; v.Kind == yaml.AliasNode {
				return m.Content[i], v.Alias, true
			}
			return m.Content[i], m.Content[i+1], false
		}
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Tag != "!!merge" {
			continue
		}
		from := []*yaml.Node{m.Content[i+1]}
		if from[0].Kind == yaml.SequenceNode {
			from = from[0].Content
		}
		for _, f := range from {
			if f.Kind == yaml.AliasNode {
				f = f.Alias
			}
			if k, v, _ := entry(f, key); v != nil {
				return k, v, true
			}
		}
	}
	return nil, nil, false
}

func value(m *yaml.Node, key string) *yaml.Node { _, v, _ := entry(m, key); return v }
func text(m *yaml.Node, key string) string {
	if v := value(m, key); v != nil && v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
		return v.Value
	}
	return ""
}

func yes(m *yaml.Node, key string) bool { return text(m, key) == "true" }

// Draft lit les réglages modifiables du service.
func (p Project) Draft() (core.Draft, error) {
	at, svc, err := p.place()
	if err != nil {
		return core.Draft{}, err
	}
	note := &core.FileNote{Path: p.Files[at].Path, Kept: []string{}}
	d := core.Draft{
		Name: p.Service, Stack: p.Name, Mode: "replicated", Replicas: 1,
		Image: text(svc, "image"), Command: []string{},
		Env: []core.EnvVar{}, Ports: []core.DraftPort{}, Mounts: []core.Mount{}, Networks: []string{},
		Secrets: []core.DraftFile{}, Configs: []core.DraftFile{}, Version: p.Sum(), File: note,
	}
	keep := func(s string) { note.Kept = append(note.Kept, s) }
	switch {
	case value(svc, "build") != nil:
		note.FixedImage = true
		if d.Image == "" {
			d.Image = p.Name + "-" + p.Service
		}
		keep("L'image est construite sur le serveur : elle ne se change pas d'ici.")
	case strings.Contains(d.Image, "$"):
		note.FixedImage = true
		keep("La version de l'image vient d'une variable de votre fichier .env : " + d.Image)
	}
	if value(svc, "env_file") != nil {
		keep("Une partie des variables vient d'un fichier .env : elle reste dans ce fichier.")
	}
	for _, e := range variables(value(svc, "environment")) {
		v := core.EnvVar{Name: e.name, Value: e.raw}
		if !reference.MatchString(e.raw) {
			v = core.ParseEnv(e.name + "=" + e.raw)
		}
		d.Env = append(d.Env, v)
	}
	for _, n := range items(value(svc, "ports")) {
		if x, ok := port(n); ok {
			d.Ports = append(d.Ports, x)
		} else {
			keep("Port gardé tel quel : " + brief(n))
		}
	}
	names := p.volumes()
	for _, n := range items(value(svc, "volumes")) {
		if x, ok := p.mount(n, names); ok {
			d.Mounts = append(d.Mounts, x)
		} else {
			keep("Volume gardé tel quel : " + brief(n))
		}
	}
	command, ok := words(value(svc, "command"))
	switch {
	case !ok || core.HidesSecret(command):
		d.CommandHidden = true
	default:
		d.Command = command
	}
	memory, cpus := limitNodes(svc)
	if memory != "" {
		if n, err := units.RAMInBytes(memory); err == nil {
			d.Limits.MemoryBytes = n
		} else {
			keep("Limite de mémoire gardée telle quelle : " + memory)
		}
	}
	if cpus != "" {
		if n, err := strconv.ParseFloat(cpus, 64); err == nil {
			d.Limits.CPUs = n
		} else {
			keep("Limite de processeur gardée telle quelle : " + cpus)
		}
	}
	d.Fine = fine(svc, keep)
	return d, nil
}

type variable struct{ name, raw string }

func variables(n *yaml.Node) []variable {
	out := []variable{}
	if n == nil {
		return out
	}
	if n.Kind == yaml.SequenceNode {
		for _, x := range n.Content {
			name, raw, _ := strings.Cut(x.Value, "=")
			out = append(out, variable{name, raw})
		}
		return out
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Tag == "!!merge" {
			continue
		}
		v := n.Content[i+1]
		if v.Kind == yaml.AliasNode {
			v = v.Alias
		}
		raw := v.Value
		if v.Tag == "!!null" {
			raw = ""
		}
		out = append(out, variable{n.Content[i].Value, raw})
	}
	return out
}

func items(n *yaml.Node) []*yaml.Node {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	return n.Content
}

func brief(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	for _, k := range []string{"target", "source"} {
		if v := text(n, k); v != "" {
			return v
		}
	}
	return "forme particulière"
}

func number(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= 65535
}

func port(n *yaml.Node) (core.DraftPort, bool) {
	out := core.DraftPort{Protocol: "tcp", Mode: "ingress"}
	if n.Kind == yaml.ScalarNode {
		m := simplePort.FindStringSubmatch(n.Value)
		if m == nil {
			return out, false
		}
		out.Published, _ = strconv.Atoi(m[1])
		out.Target, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			out.Protocol = m[3]
		}
		return out, out.Published <= 65535 && out.Target > 0 && out.Target <= 65535
	}
	if n.Kind != yaml.MappingNode || value(n, "host_ip") != nil {
		return out, false
	}
	var ok bool
	if out.Target, ok = number(text(n, "target")); !ok || out.Target == 0 {
		return out, false
	}
	if s := text(n, "published"); s != "" {
		if out.Published, ok = number(s); !ok {
			return out, false
		}
	}
	if s := text(n, "protocol"); s != "" {
		out.Protocol = s
	}
	return out, slices.Contains([]string{"tcp", "udp", "sctp"}, out.Protocol)
}

// volumes donne le vrai nom de chaque volume déclaré, par clé.
func (p Project) volumes() map[string]string {
	out := map[string]string{}
	for _, f := range p.Files {
		root, err := parse(f.Text)
		if err != nil {
			continue
		}
		list := value(root, "volumes")
		if list == nil || list.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(list.Content); i += 2 {
			key, v := list.Content[i].Value, list.Content[i+1]
			if v.Kind == yaml.AliasNode {
				v = v.Alias
			}
			real := p.Name + "_" + key
			ext := value(v, "external")
			switch {
			case text(v, "name") != "":
				real = text(v, "name")
			case ext != nil && ext.Kind == yaml.MappingNode && text(ext, "name") != "":
				real = text(ext, "name")
			case yes(v, "external"):
				real = key
			}
			out[key] = real
		}
	}
	return out
}

func (p Project) mount(n *yaml.Node, names map[string]string) (core.Mount, bool) {
	var out core.Mount
	source := ""
	if n.Kind == yaml.ScalarNode {
		parts := strings.Split(n.Value, ":")
		if strings.Contains(n.Value, "$") || len(parts) > 3 {
			return out, false
		}
		if len(parts) == 1 {
			out.Type, out.Target = "volume", parts[0]
			return out, path.IsAbs(out.Target)
		}
		source, out.Target = parts[0], parts[1]
		out.ReadOnly = len(parts) == 3 && slices.Contains(strings.Split(parts[2], ","), "ro")
		out.Type = "volume"
		if strings.ContainsAny(source[:min(1, len(source))], "./~") {
			out.Type = "bind"
		}
	} else {
		out.Type, source, out.Target, out.ReadOnly = text(n, "type"), text(n, "source"), text(n, "target"), yes(n, "read_only")
		if strings.Contains(source+out.Target, "$") {
			return out, false
		}
	}
	switch out.Type {
	case "bind":
		if source == "" || source[0] == '~' {
			return out, false
		}
		if !path.IsAbs(source) {
			source = path.Join(p.Dir, source)
		}
		out.Source = path.Clean(source)
	case "volume":
		out.Source = source
		if real := names[source]; real != "" {
			if strings.Contains(real, "$") {
				return out, false
			}
			out.Source = real
		}
	default:
		return out, false
	}
	return out, path.IsAbs(out.Target)
}

// words découpe une commande comme le fait Compose.
func words(n *yaml.Node) ([]string, bool) {
	switch {
	case n == nil || n.Tag == "!!null":
		return []string{}, true
	case n.Kind == yaml.ScalarNode:
		out, err := shellwords.Parse(n.Value)
		return out, err == nil
	case n.Kind != yaml.SequenceNode:
		return nil, false
	}
	out := []string{}
	for _, x := range n.Content {
		if x.Kind != yaml.ScalarNode {
			return nil, false
		}
		out = append(out, x.Value)
	}
	return out, true
}

func limitNodes(svc *yaml.Node) (memory, cpus string) {
	l := value(value(value(svc, "deploy"), "resources"), "limits")
	memory, cpus = text(l, "memory"), text(l, "cpus")
	if s := text(svc, "mem_limit"); s != "" {
		memory = s
	}
	if s := text(svc, "cpus"); s != "" {
		cpus = s
	}
	return memory, cpus
}

// Followers liste les services qui vivent dans le réseau de celui-ci.
func (p Project) Followers() []string {
	out := []string{}
	for _, f := range p.Files {
		root, err := parse(f.Text)
		if err != nil {
			continue
		}
		list := value(root, "services")
		if list == nil || list.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(list.Content); i += 2 {
			if name := list.Content[i].Value; text(list.Content[i+1], "network_mode") == "service:"+p.Service && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}
