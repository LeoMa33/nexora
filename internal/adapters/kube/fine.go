package kube

import (
	"cmp"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/LeoMa33/nexora/internal/core"
)

// fineOf lit les réglages fins d'un service.
func fineOf(t *corev1.PodTemplateSpec) core.Fine {
	c := pick(t)
	out := core.Fine{Relaunch: core.RelaunchAlways, Health: probeOf(c), CapAdd: []string{}, Reserved: amounts(c.Resources.Requests)}
	if g := t.Spec.TerminationGracePeriodSeconds; g != nil && *g != corev1.DefaultTerminationGracePeriodSeconds {
		out.Grace = int(*g)
	}
	pod, safe := t.Spec.SecurityContext, c.SecurityContext
	if pod == nil {
		pod = &corev1.PodSecurityContext{}
	}
	if safe == nil {
		safe = &corev1.SecurityContext{}
	}
	if n := cmp.Or(safe.RunAsUser, pod.RunAsUser); n != nil {
		out.User = strconv.FormatInt(*n, 10)
		if g := cmp.Or(safe.RunAsGroup, pod.RunAsGroup); g != nil {
			out.User += ":" + strconv.FormatInt(*g, 10)
		}
	}
	out.ReadOnly = safe.ReadOnlyRootFilesystem != nil && *safe.ReadOnlyRootFilesystem
	out.NoNewPrivileges = safe.AllowPrivilegeEscalation != nil && !*safe.AllowPrivilegeEscalation
	if x := safe.Capabilities; x != nil {
		out.DropAll, out.CapAdd = slices.Contains(names(x.Drop), "ALL"), names(x.Add)
	}
	return out
}

func names(list []corev1.Capability) []string {
	out := []string{}
	for _, c := range list {
		out = append(out, string(c))
	}
	return core.Caps(out)
}

func amounts(r corev1.ResourceList) core.Limits {
	out := core.Limits{}
	if v, ok := r[corev1.ResourceCPU]; ok {
		out.CPUs = v.AsApproximateFloat64()
	}
	if v, ok := r[corev1.ResourceMemory]; ok {
		out.MemoryBytes = v.Value()
	}
	return out
}

// probeOf résume les vérifications du conteneur. Celles qui ne se contredisent
// pas tiennent en une seule.
func probeOf(c *corev1.Container) core.Probe {
	ready, alive, start := c.ReadinessProbe, c.LivenessProbe, c.StartupProbe
	p := cmp.Or(alive, ready)
	kept := core.Probe{Kind: core.ProbeKept, Test: []string{}}
	switch {
	case p == nil && start == nil:
		return core.Probe{Kind: core.ProbeNone, Test: []string{}}
	case p == nil, ready != nil && alive != nil && !reflect.DeepEqual(ready.ProbeHandler, alive.ProbeHandler),
		start != nil && !reflect.DeepEqual(start.ProbeHandler, p.ProbeHandler):
		return kept
	}
	out := core.Probe{Test: []string{}, Restart: alive != nil,
		Every: int(cmp.Or(p.PeriodSeconds, 10)), Wait: int(cmp.Or(p.TimeoutSeconds, 1)), Tries: int(cmp.Or(p.FailureThreshold, 3)), Start: int(p.InitialDelaySeconds)}
	if start != nil {
		out.Start = max(0, int(cmp.Or(start.PeriodSeconds, 10)*cmp.Or(start.FailureThreshold, 3))-out.Every*out.Tries-quickProbe)
	}
	switch {
	case p.Exec != nil && len(p.Exec.Command) > 0:
		out.Kind = core.ProbeCommand
		run := p.Exec.Command
		if len(run) == 3 && (run[0] == "/bin/sh" || run[0] == "sh") && run[1] == "-c" {
			out.Test = []string{"CMD-SHELL", run[2]}
		} else {
			out.Test = append([]string{"CMD"}, run...)
		}
		if core.HidesSecret(out.Test[1:]) {
			return kept
		}
	case p.HTTPGet != nil:
		h := p.HTTPGet
		if h.Host != "" || len(h.HTTPHeaders) > 0 || h.Scheme != "" && h.Scheme != corev1.URISchemeHTTP {
			return kept
		}
		out.Kind, out.Path, out.Port = core.ProbeHTTP, cmp.Or(h.Path, "/"), portOf(c, h.Port)
	case p.TCPSocket != nil && p.TCPSocket.Host == "":
		out.Kind, out.Port = core.ProbeTCP, portOf(c, p.TCPSocket.Port)
	default:
		return kept
	}
	if out.Kind != core.ProbeCommand && out.Port == 0 {
		return kept
	}
	return out
}

func portOf(c *corev1.Container, p intstr.IntOrString) int {
	if p.Type == intstr.Int {
		return p.IntValue()
	}
	for _, x := range c.Ports {
		if x.Name == p.StrVal {
			return int(x.ContainerPort)
		}
	}
	return 0
}

const quickProbe = 5 // secondes entre deux essais au démarrage

// setProbe dit quand le service est prêt et, si on le demande, le relance
// quand il ne répond plus.
func setProbe(c *corev1.Container, p core.Probe) {
	h := corev1.ProbeHandler{}
	port := intstr.FromInt32(int32(p.Port))
	switch p.Kind {
	case core.ProbeNone:
		c.ReadinessProbe, c.LivenessProbe, c.StartupProbe = nil, nil, nil
		return
	case core.ProbeCommand:
		run := p.Test[1:]
		if p.Test[0] == "CMD-SHELL" {
			run = []string{"/bin/sh", "-c", p.Test[1]}
		}
		h.Exec = &corev1.ExecAction{Command: run}
	case core.ProbeHTTP:
		h.HTTPGet = &corev1.HTTPGetAction{Path: p.Path, Port: port}
	case core.ProbeTCP:
		h.TCPSocket = &corev1.TCPSocketAction{Port: port}
	default:
		return
	}
	every, tries := cmp.Or(p.Every, 10), cmp.Or(p.Tries, 3)
	probe := func(every, tries int) *corev1.Probe {
		return &corev1.Probe{ProbeHandler: h, PeriodSeconds: int32(every), TimeoutSeconds: int32(cmp.Or(p.Wait, 5)), FailureThreshold: int32(tries)}
	}
	c.ReadinessProbe, c.LivenessProbe, c.StartupProbe = probe(min(every, 10), tries), nil, nil
	if !p.Restart {
		c.ReadinessProbe = probe(every, tries)
		return
	}
	c.LivenessProbe = probe(every, tries)
	// Le démarrage a droit à son délai, plus les essais qui auraient suivi.
	c.StartupProbe = probe(quickProbe, (p.Start+every*tries)/quickProbe+1)
}

// health reprend le contrôle de santé de Docker.
func health(h *core.Health, c *corev1.Container) {
	if h == nil || len(h.Test) < 2 {
		return
	}
	s := func(d time.Duration) int { return max(1, int(d.Round(time.Second).Seconds())) }
	setProbe(c, core.Probe{Kind: core.ProbeCommand, Test: h.Test, Every: s(h.Interval), Wait: s(h.Timeout), Tries: max(1, h.Retries), Start: int(h.StartPeriod.Seconds()), Restart: true})
}

// fillFine ne touche qu'aux réglages qui changent.
func fillFine(t *corev1.PodTemplateSpec, want core.Fine) {
	have, c := fineOf(t), pick(t)
	if want.Reserved.MemoryBytes != have.Reserved.MemoryBytes {
		reserve(c, corev1.ResourceMemory, resource.NewQuantity(want.Reserved.MemoryBytes, resource.BinarySI))
	}
	if want.Reserved.CPUs != have.Reserved.CPUs {
		reserve(c, corev1.ResourceCPU, resource.NewMilliQuantity(int64(want.Reserved.CPUs*1000+0.5), resource.DecimalSI))
	}
	if !want.Health.Same(have.Health) {
		setProbe(c, want.Health)
	}
	if want.Grace != have.Grace {
		t.Spec.TerminationGracePeriodSeconds = nil
		if g := int64(want.Grace); g > 0 {
			t.Spec.TerminationGracePeriodSeconds = &g
		}
	}
	rights := want
	rights.Reserved, rights.Health, rights.Grace = have.Reserved, have.Health, have.Grace
	if rights.Same(have) {
		return
	}
	if c.SecurityContext == nil {
		c.SecurityContext = &corev1.SecurityContext{}
	}
	safe := c.SecurityContext
	if want.User != have.User {
		safe.RunAsUser, safe.RunAsGroup = nil, nil
		if pod := t.Spec.SecurityContext; want.User == "" && pod != nil {
			pod.RunAsUser, pod.RunAsGroup = nil, nil
		}
		user, group, _ := strings.Cut(want.User, ":")
		if n, err := strconv.ParseInt(user, 10, 64); err == nil {
			safe.RunAsUser = &n
		}
		if n, err := strconv.ParseInt(group, 10, 64); err == nil {
			safe.RunAsGroup = &n
		}
	}
	if want.ReadOnly != have.ReadOnly {
		safe.ReadOnlyRootFilesystem = &want.ReadOnly
	}
	if want.NoNewPrivileges != have.NoNewPrivileges {
		more := !want.NoNewPrivileges
		safe.AllowPrivilegeEscalation = &more
	}
	if want.DropAll == have.DropAll && slices.Equal(core.Caps(want.CapAdd), have.CapAdd) {
		return
	}
	if safe.Capabilities == nil {
		safe.Capabilities = &corev1.Capabilities{}
	}
	x := safe.Capabilities
	if want.DropAll != have.DropAll {
		x.Drop = slices.DeleteFunc(x.Drop, func(c corev1.Capability) bool { return strings.EqualFold(string(c), "ALL") })
		if want.DropAll {
			x.Drop = append(x.Drop, "ALL")
		}
	}
	x.Add = nil
	for _, c := range core.Caps(want.CapAdd) {
		x.Add = append(x.Add, corev1.Capability(c))
	}
}

func reserve(c *corev1.Container, name corev1.ResourceName, v *resource.Quantity) {
	if v.IsZero() {
		delete(c.Resources.Requests, name)
		return
	}
	if c.Resources.Requests == nil {
		c.Resources.Requests = corev1.ResourceList{}
	}
	c.Resources.Requests[name] = *v
}
