package composefile

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/docker/go-units"
	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

const noNewPrivileges = "no-new-privileges"

// fine lit les réglages fins. Ce qui dépend d'une variable du projet est gardé
// tel quel.
func fine(svc *yaml.Node, keep func(string)) core.Fine {
	out := core.Fine{Health: health(value(svc, "healthcheck")), CapAdd: []string{}}
	if s := reservation(svc); s != "" {
		if n, err := units.RAMInBytes(s); err == nil {
			out.Reserved.MemoryBytes = n
		} else {
			keep("Réservation de mémoire gardée telle quelle : " + s)
		}
	}
	out.User, out.ReadOnly, out.Init = text(svc, "user"), yes(svc, "read_only"), yes(svc, "init")
	for _, n := range items(value(svc, "security_opt")) {
		out.NoNewPrivileges = out.NoNewPrivileges || privileges(n) && !strings.HasSuffix(n.Value, "false")
	}
	out.DropAll = slices.Contains(core.Caps(list(svc, "cap_drop")), "ALL")
	out.CapAdd = core.Caps(list(svc, "cap_add"))
	out.Relaunch = core.RelaunchNever
	switch s := text(svc, "restart"); {
	case s == "always", s == "unless-stopped":
		out.Relaunch = core.RelaunchAlways
	case strings.HasPrefix(s, "on-failure"):
		out.Relaunch = core.RelaunchFailure
	case s != "" && s != "no":
		keep("Relance gardée telle quelle : " + s)
	case s == "" && value(value(svc, "deploy"), "restart_policy") != nil:
		keep("La règle de relance de la partie « deploy » est gardée telle quelle.")
	}
	if s := text(svc, "stop_grace_period"); s != "" {
		if n, ok := seconds(s); ok {
			out.Grace = n
		} else {
			keep("Délai d'arrêt gardé tel quel : " + s)
		}
	}
	return out
}

func reservation(svc *yaml.Node) string {
	r := value(value(value(svc, "deploy"), "resources"), "reservations")
	return cmp.Or(text(svc, "mem_reservation"), text(r, "memory"))
}

func list(svc *yaml.Node, key string) []string {
	out := []string{}
	for _, n := range items(value(svc, key)) {
		out = append(out, n.Value)
	}
	return out
}

func privileges(n *yaml.Node) bool { return strings.HasPrefix(n.Value, noNewPrivileges) }

func seconds(s string) (int, bool) {
	d, err := time.ParseDuration(s)
	return int(d / time.Second), err == nil && d >= 0 && d%time.Second == 0
}

func health(n *yaml.Node) core.Probe {
	kept := core.Probe{Kind: core.ProbeKept, Test: []string{}}
	if n == nil {
		return core.ProbeOf(nil, 0, 0, 0, 0)
	}
	if n.Kind != yaml.MappingNode {
		return kept
	}
	if yes(n, "disable") {
		return core.ProbeOf([]string{"NONE"}, 0, 0, 0, 0)
	}
	var test []string
	switch t := value(n, "test"); {
	case t == nil:
	case t.Kind == yaml.ScalarNode:
		test = []string{"CMD-SHELL", t.Value}
	default:
		for _, x := range items(t) {
			test = append(test, x.Value)
		}
	}
	for i, s := range test {
		// Une variable du projet n'a pas de sens hors du fichier.
		plain := strings.ReplaceAll(s, "$$", "")
		if strings.Contains(plain, "$") {
			return kept
		}
		test[i] = strings.ReplaceAll(s, "$$", "$")
	}
	at := [3]time.Duration{}
	for i, key := range []string{"interval", "timeout", "start_period"} {
		if s := text(n, key); s != "" {
			d, err := time.ParseDuration(s)
			if err != nil {
				return kept
			}
			at[i] = d
		}
	}
	tries := 0
	if s := text(n, "retries"); s != "" {
		var err error
		if tries, err = strconv.Atoi(s); err != nil {
			return kept
		}
	}
	return core.ProbeOf(test, at[0], at[1], at[2], tries)
}

// fine n'écrit que les réglages qui changent.
func (f *file) fine(have, want core.Fine) {
	if have.Reserved.MemoryBytes != want.Reserved.MemoryBytes {
		f.reserve(size(want.Reserved.MemoryBytes))
	}
	if !have.Health.Same(want.Health) {
		f.change("healthcheck", func(old *yaml.Node) *yaml.Node { return healthNode(old, want.Health) })
	}
	if have.User != want.User {
		f.change("user", func(*yaml.Node) *yaml.Node {
			if want.User == "" {
				return nil
			}
			return quoted(want.User)
		})
	}
	flag := func(key string, have, want bool) {
		if have != want {
			f.change(key, func(*yaml.Node) *yaml.Node {
				if !want {
					return nil
				}
				return word("true")
			})
		}
	}
	flag("read_only", have.ReadOnly, want.ReadOnly)
	flag("init", have.Init, want.Init)
	if have.NoNewPrivileges != want.NoNewPrivileges {
		f.toggle("security_opt", privileges, want.NoNewPrivileges, noNewPrivileges+":true")
	}
	if have.DropAll != want.DropAll {
		f.toggle("cap_drop", func(n *yaml.Node) bool { return strings.EqualFold(n.Value, "ALL") }, want.DropAll, "ALL")
	}
	if caps := core.Caps(want.CapAdd); !slices.Equal(core.Caps(have.CapAdd), caps) {
		f.change("cap_add", func(old *yaml.Node) *yaml.Node {
			if old == nil || old.Kind != yaml.SequenceNode {
				old = &yaml.Node{Kind: yaml.SequenceNode}
			}
			content := []*yaml.Node{}
			for _, c := range caps {
				content = append(content, word(c))
			}
			return filled(old, content)
		})
	}
	if have.Relaunch != want.Relaunch {
		f.change("restart", func(*yaml.Node) *yaml.Node {
			switch want.Relaunch {
			case core.RelaunchFailure:
				return word("on-failure")
			case core.RelaunchNever:
				return nil
			}
			return word("unless-stopped")
		})
	}
	if have.Grace != want.Grace {
		f.change("stop_grace_period", func(*yaml.Node) *yaml.Node {
			if want.Grace == 0 {
				return nil
			}
			return word(strconv.Itoa(want.Grace) + "s")
		})
	}
}

func (f *file) reserve(val string) {
	root, err := parse(f.text)
	if f.err != nil || err != nil {
		f.err = cmp.Or(f.err, error(errForm))
		return
	}
	svc := value(value(root, "services"), f.p.Service)
	if value(svc, "mem_reservation") != nil {
		f.change("mem_reservation", func(*yaml.Node) *yaml.Node {
			if val == "" {
				return nil
			}
			return word(val)
		})
		return
	}
	f.change("deploy", func(old *yaml.Node) *yaml.Node {
		return within(old, []string{"resources", "reservations", "memory"}, val)
	})
}

// toggle ajoute une ligne à une liste, ou retire celles qui lui ressemblent.
func (f *file) toggle(key string, like func(*yaml.Node) bool, on bool, line string) {
	f.change(key, func(old *yaml.Node) *yaml.Node {
		if old == nil || old.Kind != yaml.SequenceNode {
			old = &yaml.Node{Kind: yaml.SequenceNode}
		}
		content := slices.DeleteFunc(slices.Clone(old.Content), like)
		if on {
			content = append(content, word(line))
		}
		return filled(old, content)
	})
}

func healthNode(old *yaml.Node, p core.Probe) *yaml.Node {
	switch p.Kind {
	case core.ProbeKept:
		return old
	case core.ProbeNone:
		return &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{word("disable"), word("true")}}
	case core.ProbeCommand:
	default:
		return nil
	}
	if old == nil || old.Kind != yaml.MappingNode {
		old = &yaml.Node{Kind: yaml.MappingNode}
	}
	set := func(key string, v *yaml.Node) {
		i := 0
		for i < len(old.Content) && old.Content[i].Value != key {
			i += 2
		}
		switch {
		case i < len(old.Content) && v == nil:
			old.Content = slices.Delete(old.Content, i, i+2)
		case i < len(old.Content):
			old.Content[i+1] = v
		case v != nil:
			old.Content = append(old.Content, word(key), v)
		}
	}
	was := health(old)
	set("disable", nil)
	if !slices.Equal(was.Test, p.Test) {
		test := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, a := range p.Test {
			test.Content = append(test.Content, quoted(strings.ReplaceAll(a, "$", "$$")))
		}
		set("test", test)
	}
	number := func(key string, had, n int, unit string) {
		switch {
		case had == n:
		case n == 0:
			set(key, nil)
		default:
			set(key, word(strconv.Itoa(n)+unit))
		}
	}
	number("interval", was.Every, p.Every, "s")
	number("timeout", was.Wait, p.Wait, "s")
	number("start_period", was.Start, p.Start, "s")
	number("retries", was.Tries, p.Tries, "")
	return old
}
