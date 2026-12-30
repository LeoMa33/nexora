package swarm

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

// fineOf lit les réglages fins d'un service.
func fineOf(t swarm.TaskSpec) core.Fine {
	out := core.Fine{Health: core.Probe{Kind: core.ProbeAuto, Test: []string{}}, CapAdd: []string{}}
	if r := t.Resources; r != nil && r.Reservations != nil {
		out.Reserved = core.Limits{CPUs: float64(r.Reservations.NanoCPUs) / 1e9, MemoryBytes: r.Reservations.MemoryBytes}
	}
	out.Relaunch = core.RelaunchAlways
	if p := t.RestartPolicy; p != nil {
		switch p.Condition {
		case swarm.RestartPolicyConditionOnFailure:
			out.Relaunch = core.RelaunchFailure
		case swarm.RestartPolicyConditionNone:
			out.Relaunch = core.RelaunchNever
		}
	}
	c := t.ContainerSpec
	if c == nil {
		return out
	}
	if h := c.Healthcheck; h != nil {
		out.Health = core.ProbeOf(h.Test, h.Interval, h.Timeout, h.StartPeriod, h.Retries)
	}
	out.User, out.ReadOnly = c.User, c.ReadOnly
	out.NoNewPrivileges = c.Privileges != nil && c.Privileges.NoNewPrivileges
	out.DropAll, out.CapAdd = slices.Contains(core.Caps(c.CapabilityDrop), "ALL"), core.Caps(c.CapabilityAdd)
	out.Init = c.Init != nil && *c.Init
	if c.StopGracePeriod != nil {
		out.Grace = int((*c.StopGracePeriod + time.Second - 1) / time.Second)
	}
	return out
}

// fillFine ne touche qu'aux réglages qui changent.
func fillFine(t *swarm.TaskSpec, want core.Fine) {
	have := fineOf(*t)
	c := t.ContainerSpec
	if want.Reserved != have.Reserved {
		fillReserved(t, want.Reserved)
	}
	if !want.Health.Same(have.Health) {
		c.Healthcheck = healthFrom(want.Health, c.Healthcheck)
	}
	c.User = want.User
	c.ReadOnly = want.ReadOnly
	if want.NoNewPrivileges != have.NoNewPrivileges {
		if c.Privileges == nil {
			c.Privileges = &swarm.Privileges{}
		}
		c.Privileges.NoNewPrivileges = want.NoNewPrivileges
	}
	if want.DropAll != have.DropAll {
		c.CapabilityDrop = dropAll(c.CapabilityDrop, want.DropAll)
	}
	if caps := core.Caps(want.CapAdd); !slices.Equal(caps, have.CapAdd) {
		c.CapabilityAdd = nil
		for _, x := range caps {
			if x != "ALL" {
				x = "CAP_" + x
			}
			c.CapabilityAdd = append(c.CapabilityAdd, x)
		}
	}
	if want.Init != have.Init {
		c.Init = &want.Init
	}
	if w := cmp.Or(want.Relaunch, core.RelaunchAlways); w != have.Relaunch {
		if t.RestartPolicy == nil {
			t.RestartPolicy = &swarm.RestartPolicy{}
		}
		t.RestartPolicy.Condition = map[string]swarm.RestartPolicyCondition{
			core.RelaunchAlways: swarm.RestartPolicyConditionAny, core.RelaunchFailure: swarm.RestartPolicyConditionOnFailure, core.RelaunchNever: swarm.RestartPolicyConditionNone,
		}[w]
	}
	if want.Grace != have.Grace {
		c.StopGracePeriod = nil
		if want.Grace > 0 {
			d := time.Duration(want.Grace) * time.Second
			c.StopGracePeriod = &d
		}
	}
}

func fillReserved(t *swarm.TaskSpec, l core.Limits) {
	if t.Resources == nil {
		t.Resources = &swarm.ResourceRequirements{}
	}
	if t.Resources.Reservations == nil {
		t.Resources.Reservations = &swarm.Resources{}
	}
	t.Resources.Reservations.NanoCPUs, t.Resources.Reservations.MemoryBytes = int64(l.CPUs*1e9+0.5), l.MemoryBytes
}

func dropAll(list []string, on bool) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(c string) bool { return strings.EqualFold(c, "ALL") })
	if on {
		list = append(list, "ALL")
	}
	return list
}

func healthFrom(p core.Probe, old *container.HealthConfig) *container.HealthConfig {
	switch p.Kind {
	case core.ProbeNone:
		return &container.HealthConfig{Test: []string{"NONE"}}
	case core.ProbeCommand:
		at := func(s int) time.Duration { return time.Duration(s) * time.Second }
		out := &container.HealthConfig{Test: p.Test, Interval: at(p.Every), Timeout: at(p.Wait), StartPeriod: at(p.Start), Retries: p.Tries}
		if old != nil {
			out.StartInterval = old.StartInterval
		}
		return out
	case core.ProbeKept:
		return old
	}
	return nil
}

// fineFacets découpe les réglages fins pour les retrouver après un redéploiement.
func fineFacets(t swarm.TaskSpec) facets {
	f, out := fineOf(t), facets{}
	out["reserved"], out["relaunch"] = raw(f.Reserved), raw(f.Relaunch)
	c := t.ContainerSpec
	if c == nil {
		return out
	}
	// La vérification est gardée entière : la fiche n'en montre pas tout.
	out["health"] = raw(c.Healthcheck)
	out["user"], out["readonly"], out["privileges"] = raw(f.User), raw(f.ReadOnly), raw(f.NoNewPrivileges)
	out["dropall"], out["capadd"], out["init"], out["grace"] = raw(f.DropAll), raw(f.CapAdd), raw(f.Init), raw(f.Grace)
	return out
}

func putFine(t *swarm.TaskSpec, name string, value json.RawMessage) error {
	if name == "health" {
		var h *container.HealthConfig
		if err := json.Unmarshal(value, &h); err != nil {
			return err
		}
		t.ContainerSpec.Healthcheck = h
		return nil
	}
	f := fineOf(*t)
	into := map[string]any{
		"reserved": &f.Reserved, "user": &f.User, "readonly": &f.ReadOnly, "privileges": &f.NoNewPrivileges,
		"dropall": &f.DropAll, "capadd": &f.CapAdd, "init": &f.Init, "grace": &f.Grace, "relaunch": &f.Relaunch,
	}[name]
	if into == nil {
		return nil // réglage d'une version plus récente de Nexora
	}
	if err := json.Unmarshal(value, into); err != nil {
		return err
	}
	fillFine(t, f)
	return nil
}

func describeFine(name string, v json.RawMessage) (string, bool) {
	switch name {
	case "reserved":
		return describe(keyLimits, v)
	case "health":
		var h *container.HealthConfig
		_ = json.Unmarshal(v, &h)
		switch {
		case h == nil:
			return "celle de l'image", false
		case len(h.Test) == 1:
			return "aucune", false
		case len(h.Test) == 0 || core.HidesSecret(h.Test[1:]):
			return "", true
		}
		return strings.Join(h.Test[1:], " "), false
	case "relaunch":
		var s string
		_ = json.Unmarshal(v, &s)
		return map[string]string{core.RelaunchAlways: "toujours", core.RelaunchFailure: "après une erreur", core.RelaunchNever: "jamais"}[s], false
	case "user":
		var s string
		_ = json.Unmarshal(v, &s)
		if s == "" {
			s = "celui de l'image"
		}
		return s, false
	case "capadd":
		var l []string
		_ = json.Unmarshal(v, &l)
		if len(l) == 0 {
			return "aucun", false
		}
		return strings.Join(l, ", "), false
	case "grace":
		var n int
		_ = json.Unmarshal(v, &n)
		if n == 0 {
			return "habituel", false
		}
		return strconv.Itoa(n) + " s", false
	}
	if string(v) == "true" {
		return "oui", false
	}
	return "non", false
}
