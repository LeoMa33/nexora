package composefile

import (
	"bytes"
	"errors"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

var (
	errShared = core.Refusal("Ce réglage vient d'un bloc partagé avec d'autres services du fichier. Modifiez le fichier directement.")
	errForm   = core.Refusal("La forme de ce fichier ne permet pas d'y faire ce changement sans risque. Modifiez-le directement.")
	dollars   = regexp.MustCompile(`\$\$|\$\{[^}]*\}|\$`)
)

// Edit renvoie le fichier modifié et son nouveau texte. volumes liste ceux qui
// existent déjà dans Docker.
func (p Project) Edit(want core.Draft, volumes []string) (at int, out string, err error) {
	have, err := p.Draft()
	if err != nil {
		return 0, "", err
	}
	at, _, err = p.place()
	if err != nil {
		return 0, "", err
	}
	if want.Version != have.Version {
		return 0, "", core.Refusal("Le fichier a changé depuis l'ouverture de cette fiche. Fermez-la puis rouvrez-la.")
	}
	was := p.Files[at].Text
	f := &file{p: p, text: strings.ReplaceAll(was, "\r\n", "\n")}
	windows := strings.Contains(was, "\r\n")

	if want.Image != have.Image {
		if have.File.FixedImage {
			return 0, "", core.Refusal("La version de cette image ne se change pas d'ici.")
		}
		f.change("image", func(old *yaml.Node) *yaml.Node {
			n := scalar(want.Image)
			if old != nil {
				n.LineComment = old.LineComment
			}
			return n
		})
	}
	if !want.CommandHidden && (have.CommandHidden || !slices.Equal(want.Command, have.Command)) {
		f.change("command", func(old *yaml.Node) *yaml.Node { return command(old, want.Command) })
	}
	if !same(want.Env, have.Env) {
		if err := knownEnv(have.Env, want.Env); err != nil {
			return 0, "", err
		}
		f.change("environment", func(old *yaml.Node) *yaml.Node { return environment(old, want.Env) })
	}
	if !same(want.Ports, have.Ports) {
		f.change("ports", func(old *yaml.Node) *yaml.Node { return ports(old, want.Ports) })
	}
	if !same(want.Mounts, have.Mounts) {
		mounts, declare := p.keys(have.Mounts, want.Mounts, volumes)
		f.change("volumes", func(old *yaml.Node) *yaml.Node { return p.mounts(old, mounts) })
		for _, d := range declare {
			f.declare(d)
		}
	}
	f.limits(have.Limits, want.Limits)
	f.fine(have.Fine, want.Fine)
	if f.err != nil {
		return 0, "", f.err
	}
	if err := p.check(at, f.text, want, have); err != nil {
		return 0, "", err
	}
	if windows {
		f.text = strings.ReplaceAll(f.text, "\n", "\r\n")
	}
	return at, f.text, nil
}

func same[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x T) bool { return !slices.Contains(b, x) })
}

func knownEnv(have, want []core.EnvVar) error {
	for _, e := range want {
		if e.Hidden && !slices.Contains(have, e) {
			return core.Refusal("La valeur de " + e.Name + " est inconnue. Saisissez-la à nouveau.")
		}
	}
	return nil
}

// check relit le résultat : le reste du fichier doit être identique, et le
// service doit avoir les réglages demandés.
func (p Project) check(at int, text string, want, have core.Draft) error {
	after := p
	after.Files = slices.Clone(p.Files)
	after.Files[at].Text = text
	got, err := after.Draft()
	if err != nil {
		return errForm
	}
	names := func(list []core.EnvVar) []string {
		out := []string{}
		for _, e := range list {
			out = append(out, e.Name)
		}
		return out
	}
	real := func(list []core.Mount, names map[string]string) []core.Mount {
		out := slices.Clone(list)
		for i, m := range out {
			if r := names[m.Source]; m.Type == "volume" && r != "" {
				out[i].Source = r
			}
		}
		return out
	}
	vols := after.volumes()
	ok := got.Image == want.Image && same(names(got.Env), names(want.Env)) && samePorts(got.Ports, want.Ports) &&
		same(real(got.Mounts, vols), real(want.Mounts, vols)) && got.Limits == want.Limits && got.Fine.Same(want.Fine) &&
		slices.Equal(got.File.Kept, have.File.Kept)
	if !ok {
		return errForm
	}
	a, err1 := rest(p.Files[at].Text, p.Service)
	b, err2 := rest(text, p.Service)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(a, b) {
		return errForm
	}
	return nil
}

func samePorts(a, b []core.DraftPort) bool {
	bare := func(l []core.DraftPort) []core.DraftPort {
		l = slices.Clone(l)
		for i := range l {
			l[i].Mode = ""
		}
		return l
	}
	return same(bare(a), bare(b))
}

// rest est le fichier sans ce que Nexora peut changer.
func rest(text, service string) (map[string]any, error) {
	all := map[string]any{}
	if err := yaml.Unmarshal([]byte(text), &all); err != nil {
		return nil, err
	}
	services, _ := all["services"].(map[string]any)
	svc, _ := services[service].(map[string]any)
	for _, k := range []string{"image", "command", "environment", "ports", "volumes", "mem_limit", "cpus", "healthcheck", "user", "read_only", "cap_drop", "cap_add", "security_opt", "init", "restart", "stop_grace_period", "mem_reservation"} {
		delete(svc, k)
	}
	if deploy, ok := svc["deploy"].(map[string]any); ok {
		if res, ok := deploy["resources"].(map[string]any); ok {
			for _, part := range []string{"limits", "reservations"} {
				if lim, ok := res[part].(map[string]any); ok {
					delete(lim, "memory")
					if part == "limits" {
						delete(lim, "cpus")
					}
					if len(lim) == 0 {
						delete(res, part)
					}
				}
			}
			if len(res) == 0 {
				delete(deploy, "resources")
			}
		}
		if len(deploy) == 0 {
			delete(svc, "deploy")
		}
	}
	delete(all, "volumes")
	return all, nil
}

// file est un texte dont on remplace une clé à la fois.
type file struct {
	p    Project
	text string
	err  error
}

func (f *file) change(key string, edit func(old *yaml.Node) *yaml.Node) {
	f.at([]string{"services", f.p.Service}, key, edit)
}

func (f *file) declare(d volume) {
	f.at(nil, "volumes", func(old *yaml.Node) *yaml.Node {
		if old == nil || old.Kind != yaml.MappingNode {
			old = &yaml.Node{Kind: yaml.MappingNode}
		}
		v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
		if d.external {
			v = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{word("external"), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"}}}
		}
		old.Content = append(old.Content, scalar(d.name), v)
		return old
	})
}

func (f *file) limits(have, want core.Limits) {
	if f.err != nil || have == want {
		return
	}
	root, err := parse(f.text)
	if err != nil {
		f.err = errForm
		return
	}
	svc := value(value(root, "services"), f.p.Service)
	one := func(short, long, val string) {
		if value(svc, short) != nil {
			f.change(short, func(*yaml.Node) *yaml.Node {
				if val == "" {
					return nil
				}
				return word(val)
			})
			return
		}
		f.change("deploy", func(old *yaml.Node) *yaml.Node { return within(old, []string{"resources", "limits", long}, val) })
	}
	if have.MemoryBytes != want.MemoryBytes {
		one("mem_limit", "memory", size(want.MemoryBytes))
	}
	if have.CPUs != want.CPUs {
		val := ""
		if want.CPUs > 0 {
			val = strconv.FormatFloat(want.CPUs, 'f', -1, 64)
		}
		one("cpus", "cpus", val)
	}
}

func size(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n%(1<<30) == 0:
		return strconv.FormatInt(n>>30, 10) + "g"
	case n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + "m"
	}
	return strconv.FormatInt(n, 10) + "b"
}

// within pose une valeur au bout d'un chemin, ou la retire avec les blocs
// qu'elle laisse vides.
func within(m *yaml.Node, path []string, val string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		m = &yaml.Node{Kind: yaml.MappingNode}
	}
	i := 0
	for i < len(m.Content) && m.Content[i].Value != path[0] {
		i += 2
	}
	var next *yaml.Node
	if i < len(m.Content) {
		next = m.Content[i+1]
	}
	switch {
	case len(path) > 1:
		next = within(next, path[1:], val)
	case val == "":
		next = nil
	default:
		next = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val, Style: yaml.DoubleQuotedStyle}
	}
	switch {
	case next == nil && i < len(m.Content):
		m.Content = slices.Delete(m.Content, i, i+2)
	case next == nil:
	case i < len(m.Content):
		m.Content[i+1] = next
	default:
		m.Content = append(m.Content, word(path[0]), next)
	}
	if len(m.Content) == 0 {
		return nil
	}
	return m
}

// at réécrit les seules lignes d'une clé.
func (f *file) at(parents []string, key string, edit func(old *yaml.Node) *yaml.Node) {
	if f.err != nil {
		return
	}
	root, err := parse(f.text)
	if err != nil {
		f.err = errForm
		return
	}
	block, column := root, 1
	for _, name := range parents {
		k, v, shared := entry(block, name)
		if v == nil || shared || v.Kind != yaml.MappingNode || v.Style&yaml.FlowStyle != 0 || len(v.Content) == 0 || v.Line <= k.Line {
			f.err = errForm
			return
		}
		block = v
	}
	if len(block.Content) > 0 {
		column = block.Content[0].Column
	}
	lines := strings.Split(f.text, "\n")
	pad := strings.Repeat(" ", column-1)
	name, _, shared := entry(block, key)
	if shared {
		f.err = errShared
		return
	}
	if name == nil {
		made := edit(nil)
		if made == nil {
			return
		}
		last := 1
		if n := len(block.Content); n > 0 {
			last = end(lines, block.Content[n-2])
		}
		text, err := render(word(key), made, pad)
		if err != nil {
			f.err = errForm
			return
		}
		if len(parents) == 0 {
			text = append([]string{""}, text...)
		}
		f.text = strings.Join(slices.Insert(lines, last, text...), "\n")
		if !strings.HasSuffix(f.text, "\n") {
			f.text += "\n"
		}
		return
	}
	from, to := name.Line-1, end(lines, name)
	part := slices.Clone(lines[from:to])
	for i := range part {
		part[i] = strings.TrimPrefix(part[i], pad)
	}
	// Relire ces seules lignes garde leurs commentaires, et refuse celles qui
	// dépendent d'une autre partie du fichier.
	own, err := parse(strings.Join(part, "\n") + "\n")
	if err != nil || own.Kind != yaml.MappingNode || len(own.Content) != 2 {
		f.err = errShared
		return
	}
	if anchored(own) {
		f.err = errShared
		return
	}
	made := edit(own.Content[1])
	var text []string
	if made != nil {
		if text, err = render(own.Content[0], made, pad); err != nil {
			f.err = errForm
			return
		}
	}
	f.text = strings.Join(slices.Replace(lines, from, to, text...), "\n")
}

// anchored est vrai si un autre endroit du fichier peut reprendre ce bloc.
func anchored(n *yaml.Node) bool {
	return n.Anchor != "" || slices.ContainsFunc(n.Content, anchored)
}

// end est la ligne qui suit la valeur d'une clé.
func end(lines []string, key *yaml.Node) int {
	last := key.Line
	for i := key.Line; i < len(lines); i++ {
		bare := strings.TrimLeft(lines[i], " ")
		if strings.TrimSpace(bare) == "" {
			continue
		}
		col := len(lines[i]) - len(bare) + 1
		item := strings.HasPrefix(bare, "- ") || bare == "-"
		if col < key.Column || col == key.Column && !item {
			break
		}
		last = i + 1
	}
	return last
}

func render(key, val *yaml.Node, pad string) ([]string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{key, val}}), enc.Close()); err != nil {
		return nil, err
	}
	out := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	for i := range out {
		if out[i] != "" {
			out[i] = pad + out[i]
		}
	}
	return out, nil
}

func word(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }

// scalar est toujours un texte : « 123 » ou « yes » gagnent des guillemets.
func scalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func quoted(s string) *yaml.Node {
	n := scalar(s)
	n.Style = yaml.DoubleQuotedStyle
	return n
}

// literal évite que Compose prenne le « $ » d'une valeur pour une variable.
func literal(name, s string) string {
	if reference.MatchString(s) {
		return s
	}
	if core.IsSensitive(name, s) {
		return strings.ReplaceAll(s, "$", "$$")
	}
	return dollars.ReplaceAllStringFunc(s, func(x string) string {
		if x == "$" {
			return "$$"
		}
		return x
	})
}

func command(old *yaml.Node, args []string) *yaml.Node {
	if len(args) == 0 {
		return nil
	}
	out := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	if old != nil && old.Kind == yaml.SequenceNode {
		out.Style = old.Style
	}
	for _, a := range args {
		out.Content = append(out.Content, quoted(literal("", a)))
	}
	return out
}

func environment(old *yaml.Node, want []core.EnvVar) *yaml.Node {
	left := map[string]core.EnvVar{}
	for _, e := range want {
		left[e.Name] = e
	}
	if old == nil || old.Kind != yaml.SequenceNode && old.Kind != yaml.MappingNode {
		old = &yaml.Node{Kind: yaml.MappingNode}
	}
	list := old.Kind == yaml.SequenceNode
	content := []*yaml.Node{}
	add := func(nodes ...*yaml.Node) { content = append(content, nodes...) }
	step := 2
	if list {
		step = 1
	}
	for i := 0; i+step <= len(old.Content); i += step {
		k, v := old.Content[i], old.Content[i+step-1]
		name, raw := k.Value, v.Value
		if list {
			name, raw, _ = strings.Cut(k.Value, "=")
		} else if v.Tag == "!!null" {
			raw = ""
		}
		e, ok := left[name]
		if !ok {
			continue
		}
		delete(left, name)
		if !e.Hidden && e.Value != raw {
			if list {
				k.Value = name + "=" + literal(name, e.Value)
			} else {
				fresh := scalar(literal(name, e.Value))
				fresh.LineComment = v.LineComment
				if v.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
					fresh.Style = v.Style
				}
				v = fresh
			}
		}
		if list {
			add(k)
		} else {
			add(k, v)
		}
	}
	for _, e := range want {
		if _, ok := left[e.Name]; !ok {
			continue
		}
		if list {
			add(scalar(e.Name + "=" + literal(e.Name, e.Value)))
		} else {
			add(scalar(e.Name), scalar(literal(e.Name, e.Value)))
		}
	}
	return filled(old, content)
}

// filled remet les lignes dans leur bloc, ou retire la clé s'il est vide. Une
// liste écrite sur une ligne le reste.
func filled(old *yaml.Node, content []*yaml.Node) *yaml.Node {
	if len(content) == 0 {
		return nil
	}
	old.Content = content
	return old
}

func ports(old *yaml.Node, want []core.DraftPort) *yaml.Node {
	if old == nil || old.Kind != yaml.SequenceNode {
		old = &yaml.Node{Kind: yaml.SequenceNode}
	}
	left := slices.Clone(want)
	take := func(ok func(core.DraftPort) bool) (core.DraftPort, bool) {
		i := slices.IndexFunc(left, ok)
		if i < 0 {
			return core.DraftPort{}, false
		}
		x := left[i]
		left = slices.Delete(left, i, i+1)
		return x, true
	}
	// D'abord les lignes inchangées, pour ne pas leur donner la valeur d'une autre.
	kept := map[int]bool{}
	for i, n := range old.Content {
		if x, ok := port(n); ok {
			_, kept[i] = take(func(w core.DraftPort) bool {
				return w.Target == x.Target && w.Published == x.Published && w.Protocol == x.Protocol
			})
		} else {
			kept[i] = true
		}
	}
	content := []*yaml.Node{}
	for i, n := range old.Content {
		if !kept[i] {
			x, _ := port(n)
			w, ok := take(func(w core.DraftPort) bool { return w.Target == x.Target && w.Protocol == x.Protocol })
			if !ok {
				continue
			}
			if n.Kind == yaml.ScalarNode {
				n.Value, n.Tag, n.Style = short(w), "!!str", yaml.DoubleQuotedStyle
			} else {
				published := ""
				if w.Published > 0 {
					published = strconv.Itoa(w.Published)
				}
				n = within(n, []string{"published"}, published)
			}
		}
		content = append(content, n)
	}
	for _, w := range left {
		content = append(content, quoted(short(w)))
	}
	return filled(old, content)
}

func short(p core.DraftPort) string {
	s := strconv.Itoa(p.Target)
	if p.Published > 0 {
		s = strconv.Itoa(p.Published) + ":" + s
	}
	if p.Protocol != "tcp" {
		s += "/" + p.Protocol
	}
	return s
}

type volume struct {
	name     string
	external bool
}

// target est un volume voulu, avec sa source telle qu'elle s'écrit dans le fichier.
type target struct {
	core.Mount
	written string
}

// keys traduit le nom d'un volume Docker en sa clé dans le fichier, et liste
// les volumes à déclarer.
func (p Project) keys(have, want []core.Mount, existing []string) (out []target, declare []volume) {
	names := p.volumes()
	for _, m := range want {
		t := target{Mount: m, written: m.Source}
		if m.Type == "volume" && m.Source != "" && !slices.Contains(have, m) {
			found := false
			for key, real := range names {
				if real == m.Source {
					t.written, found = key, true
				}
			}
			if _, declared := names[m.Source]; !found && !declared {
				ext := slices.Contains(existing, m.Source)
				declare = append(declare, volume{m.Source, ext})
				names[m.Source] = p.Name + "_" + m.Source
				if ext {
					names[m.Source] = m.Source
				}
			}
		}
		out = append(out, t)
	}
	return out, declare
}

func (p Project) mounts(old *yaml.Node, want []target) *yaml.Node {
	if old == nil || old.Kind != yaml.SequenceNode {
		old = &yaml.Node{Kind: yaml.SequenceNode}
	}
	names, left, content := p.volumes(), slices.Clone(want), []*yaml.Node{}
	for _, n := range old.Content {
		x, ok := p.mount(n, names)
		if !ok {
			content = append(content, n)
			continue
		}
		i := slices.IndexFunc(left, func(w target) bool { return path.Clean(w.Target) == path.Clean(x.Target) })
		if i < 0 {
			continue
		}
		w := left[i]
		left = slices.Delete(left, i, i+1)
		if w.Mount != x {
			n = p.remount(n, x, w)
		}
		content = append(content, n)
	}
	for _, w := range left {
		content = append(content, scalar(bind(w.written, w.Target, nil, w.ReadOnly)))
	}
	return filled(old, content)
}

// remount change une ligne en gardant ses autres options.
func (p Project) remount(n *yaml.Node, x core.Mount, w target) *yaml.Node {
	if n.Kind == yaml.ScalarNode {
		parts, source, options := strings.Split(n.Value, ":"), w.written, []string(nil)
		if len(parts) > 1 && w.Source == x.Source {
			source = parts[0]
		}
		if len(parts) == 3 {
			options = slices.DeleteFunc(strings.Split(parts[2], ","), func(o string) bool { return o == "ro" || o == "rw" })
		}
		n.Value = bind(source, w.Target, options, w.ReadOnly)
		return n
	}
	if w.Source != x.Source {
		n = within(n, []string{"source"}, w.written)
	}
	if w.Type != x.Type {
		n = within(n, []string{"type"}, w.Type)
	}
	i := slices.IndexFunc(n.Content, func(k *yaml.Node) bool { return k.Value == "read_only" })
	switch {
	case i >= 0:
		n.Content[i+1] = word(strconv.FormatBool(w.ReadOnly))
	case w.ReadOnly:
		n.Content = append(n.Content, word("read_only"), word("true"))
	}
	return n
}

func bind(source, target string, options []string, readOnly bool) string {
	if readOnly {
		options = append(options, "ro")
	}
	out := target
	if source != "" {
		out = source + ":" + target
	}
	if len(options) > 0 {
		out += ":" + strings.Join(options, ",")
	}
	return out
}
