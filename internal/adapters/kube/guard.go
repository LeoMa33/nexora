package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Le choix est noté sur le service. Les règles en découlent, et Nexora les
	// remet si elles disparaissent.
	markInternet = "nexora.io/internet"
	markCallers  = "nexora.io/appelants"
	// markRule distingue les règles de Nexora des vôtres.
	markRule  = "nexora.io/regle"
	markFound = "nexora.io/adresses"

	ruleInternet = "internet"
	ruleCallers  = "appelants"

	lookupEvery = 30 * time.Second
	remember    = 24 * time.Hour
	spaceLabel  = "kubernetes.io/metadata.name"
)

// guard suit les adresses des noms permis, qui changent avec le temps.
type guard struct {
	mu    sync.Mutex
	seen  map[string]map[string]time.Time
	asked time.Time
	bad   string // la dernière recherche a échoué
}

func (r *Reader) Lookup(f func(context.Context, []string) (map[string][]string, error)) { r.lookup = f }

func (out *result) place(n corev1.Node) {
	nets := n.Spec.PodCIDRs
	if len(nets) == 0 && n.Spec.PodCIDR != "" {
		nets = []string{n.Spec.PodCIDR}
	}
	out.nets = append(out.nets, nets...)
	for _, a := range n.Status.Addresses {
		if ip, err := netip.ParseAddr(a.Address); err == nil {
			out.hosts = append(out.hosts, netip.PrefixFrom(ip, ip.BitLen()).String())
		}
	}
}

// ruled rend le choix noté sur un service. Une version à l'essai suit le
// service qu'elle remplacera.
func (out *result) ruled(l load) load {
	if of := l.meta.Annotations[markTrial]; of != "" {
		if x, ok := out.loads[of]; ok {
			l.meta.Annotations = x.meta.Annotations
		}
	}
	return l
}

func internetOf(l load) core.Internet {
	var v core.Internet
	_ = json.Unmarshal([]byte(l.meta.Annotations[markInternet]), &v)
	if v.Allow == nil {
		v.Allow = []core.Outlet{}
	}
	return v
}

func callersOf(l load) core.Callers {
	var v core.Callers
	_ = json.Unmarshal([]byte(l.meta.Annotations[markCallers]), &v)
	if v.List == nil {
		v.List = []core.Caller{}
	}
	return v
}

// fillRules montre ces choix sur chaque service.
func fillRules(out *result) {
	for i, s := range out.kube.Services {
		l := out.ruled(out.loads[s.ID])
		callers := callersOf(l)
		out.kube.Services[i].Internet, out.kube.Services[i].Callers = internetOf(l), &callers
	}
}

func selectorOf(l load) *metav1.LabelSelector {
	if s, err := metav1.ParseToLabelSelector(l.selector); err == nil && (len(s.MatchLabels) > 0 || len(s.MatchExpressions) > 0) {
		return s
	}
	return &metav1.LabelSelector{MatchLabels: l.template.Labels}
}

func (out *result) policy(l load, rule string, spec netv1.NetworkPolicySpec) netv1.NetworkPolicy {
	spec.PodSelector = *selectorOf(l)
	return netv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name: "nexora-" + l.name + "-" + rule, Namespace: l.ns, Labels: map[string]string{markOwner: manager, markRule: rule},
			// Elle part avec le service.
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: l.kind, Name: l.name, UID: l.uid}},
		},
		Spec: spec,
	}
}

func block(cidr string, but ...string) netv1.NetworkPolicyPeer {
	return netv1.NetworkPolicyPeer{IPBlock: &netv1.IPBlock{CIDR: cidr, Except: but}}
}

func portsFor(list []int) []netv1.NetworkPolicyPort {
	out := []netv1.NetworkPolicyPort{}
	for _, p := range list {
		for _, proto := range []corev1.Protocol{corev1.ProtocolTCP, corev1.ProtocolUDP} {
			at := intstr.FromInt32(int32(p))
			out = append(out, netv1.NetworkPolicyPort{Protocol: &proto, Port: &at})
		}
	}
	return out
}

func six(cidr string) bool { return strings.Contains(cidr, ":") }

// noInternet laisse passer tout ce qui n'est pas Internet : le cluster, les
// serveurs, et les réseaux privés où vivent les services de Docker.
func (out *result) noInternet(l load, v core.Internet, found map[string][]string) netv1.NetworkPolicy {
	inside := []netv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}},
		block("10.0.0.0/8"), block("172.16.0.0/12"), block("192.168.0.0/16"), block("100.64.0.0/10")}
	if slices.ContainsFunc(out.nets, six) {
		inside = append(inside, block("fc00::/7"))
	}
	for _, h := range out.hosts {
		inside = append(inside, block(h))
	}
	rules := []netv1.NetworkPolicyEgressRule{{To: inside}}
	for _, a := range v.Allow {
		list := found[a.Host]
		if _, err := netip.ParseAddr(a.Host); err == nil {
			list = []string{a.Host}
		}
		to := []netv1.NetworkPolicyPeer{}
		for _, x := range list {
			if ip, err := netip.ParseAddr(x); err == nil && (ip.Is4() || slices.ContainsFunc(out.nets, six)) {
				to = append(to, block(netip.PrefixFrom(ip, ip.BitLen()).String()))
			}
		}
		if len(to) == 0 {
			continue // une règle sans adresse ouvrirait tout
		}
		rule := netv1.NetworkPolicyEgressRule{To: to}
		if a.Port > 0 {
			rule.Ports = portsFor([]int{a.Port})
		}
		rules = append(rules, rule)
	}
	return out.policy(l, ruleInternet, netv1.NetworkPolicySpec{PolicyTypes: []netv1.PolicyType{netv1.PolicyTypeEgress}, Egress: rules})
}

// onlyCallers n'accepte que les appelants choisis. Les composants du cluster
// et les autres répliques du service passent toujours.
func (out *result) onlyCallers(l load, v core.Callers) netv1.NetworkPolicy {
	space := func(ns string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{spaceLabel: ns}}
	}
	rules := []netv1.NetworkPolicyIngressRule{{From: []netv1.NetworkPolicyPeer{
		{NamespaceSelector: space(metav1.NamespaceSystem)}, {PodSelector: selectorOf(l)}}}}
	for _, c := range v.List {
		from := []netv1.NetworkPolicyPeer{}
		if c.Service == "" {
			from = append(from, block("0.0.0.0/0", slices.DeleteFunc(slices.Clone(out.nets), six)...))
			if v6 := slices.DeleteFunc(slices.Clone(out.nets), func(n string) bool { return !six(n) }); len(v6) > 0 {
				from = append(from, block("::/0", v6...))
			}
		}
		for _, id := range slices.Sorted(maps.Keys(out.loads)) {
			x := out.loads[id]
			name := x.name
			if x.meta.Annotations[markTrial] != "" {
				name = strings.TrimSuffix(name, core.TrialSuffix)
			}
			if c.Service != "" && place(x.ns, name) == c.Service {
				from = append(from, netv1.NetworkPolicyPeer{NamespaceSelector: space(x.ns), PodSelector: selectorOf(x)})
			}
		}
		if len(from) == 0 {
			continue // une règle sans appelant ouvrirait à tous
		}
		rule := netv1.NetworkPolicyIngressRule{From: from}
		if len(c.Ports) > 0 {
			rule.Ports = portsFor(c.Ports)
		}
		rules = append(rules, rule)
	}
	return out.policy(l, ruleCallers, netv1.NetworkPolicySpec{PolicyTypes: []netv1.PolicyType{netv1.PolicyTypeIngress}, Ingress: rules})
}

// wanted calcule toutes les règles que les choix demandent.
func (out *result) wanted(found map[string][]string) map[string]netv1.NetworkPolicy {
	all := map[string]netv1.NetworkPolicy{}
	for _, l := range out.loads {
		if l.kind != "Deployment" && l.kind != "StatefulSet" && l.kind != "DaemonSet" {
			continue
		}
		l = out.ruled(l)
		if v := internetOf(l); v.Cut {
			p := out.noInternet(l, v, found)
			all[place(p.Namespace, p.Name)] = p
		}
		if v := callersOf(l); v.Only && len(out.nets) > 0 {
			p := out.onlyCallers(l, v)
			all[place(p.Namespace, p.Name)] = p
		}
	}
	return all
}

func (out *result) names() []string {
	list := []string{}
	for _, l := range out.loads {
		for _, a := range internetOf(l).Allow {
			if _, err := netip.ParseAddr(a.Host); err != nil {
				list = append(list, a.Host)
			}
		}
	}
	slices.Sort(list)
	return slices.Compact(list)
}

// enforce met les règles du cluster d'accord avec les choix notés, et dit sur
// chaque service ce qui les empêche de tenir.
func (r *Reader) enforce(ctx context.Context, s *session, out *result) {
	s.guard.mu.Lock()
	defer s.guard.mu.Unlock()
	problem := ""
	have, err := s.api.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		have = &netv1.NetworkPolicyList{}
		problem = "Les règles de réseau du cluster sont illisibles : " + err.Error()
	} else if err := r.settle(ctx, s, out, have.Items); err != nil {
		slog.Error("poser les règles de réseau", "erreur", err)
		problem = "Kubernetes a refusé la règle de réseau : " + err.Error()
	}
	for i, x := range out.kube.Services {
		pod := labels.Set(out.loads[x.ID].template.Labels)
		if x.Internet.Cut {
			why := cmp.Or(problem, rival(have.Items, out.loads[x.ID].ns, pod, netv1.PolicyTypeEgress))
			if why == "" && len(x.Internet.Allow) > 0 {
				why = s.guard.bad
			}
			out.kube.Services[i].Internet.Problem = why
		}
		if x.Callers != nil && x.Callers.Only {
			c := *x.Callers
			c.Problem = cmp.Or(problem, rival(have.Items, out.loads[x.ID].ns, pod, netv1.PolicyTypeIngress))
			out.kube.Services[i].Callers = &c
		}
	}
}

// rival trouve une règle écrite ailleurs pour les mêmes pods : Kubernetes
// additionne ce que chacune permet.
func rival(list []netv1.NetworkPolicy, ns string, pod labels.Set, way netv1.PolicyType) string {
	for _, p := range list {
		if p.Namespace != ns || p.Labels[markRule] != "" || !slices.Contains(p.Spec.PolicyTypes, way) {
			continue
		}
		if sel, err := metav1.LabelSelectorAsSelector(&p.Spec.PodSelector); err == nil && sel.Matches(pod) {
			return "La règle de réseau « " + p.Name + " », posée hors de Nexora, permet peut-être davantage."
		}
	}
	return ""
}

func (r *Reader) settle(ctx context.Context, s *session, out *result, have []netv1.NetworkPolicy) error {
	mine := map[string]netv1.NetworkPolicy{}
	for _, p := range have {
		if p.Labels[markRule] != "" && p.Labels[markOwner] == manager {
			mine[place(p.Namespace, p.Name)] = p
		}
	}
	hosts := out.names()
	s.guard.learn(mine)
	if len(hosts) > 0 && r.lookup != nil && (time.Since(s.guard.asked) > lookupEvery || slices.ContainsFunc(hosts, func(h string) bool { return len(s.guard.seen[h]) == 0 })) {
		s.guard.asked = time.Now()
		found, err := r.lookup(ctx, hosts)
		s.guard.bad = ""
		if err != nil {
			s.guard.bad = "Le pare-feu de Nexora ne répond pas : les adresses permises ne sont plus suivies."
		}
		s.guard.note(hosts, found, time.Now())
	}
	found := map[string][]string{}
	for _, h := range hosts {
		found[h] = slices.Sorted(maps.Keys(s.guard.seen[h]))
	}
	want := out.wanted(found)
	var first error
	keep := func(err error) {
		if err != nil && !apierrors.IsNotFound(err) && first == nil {
			first = err
		}
	}
	for key, p := range want {
		if p.Labels[markRule] == ruleInternet {
			if raw, err := json.Marshal(found); err == nil {
				p.Annotations = map[string]string{markFound: string(raw)}
			}
		}
		old, there := mine[key]
		api := s.api.NetworkingV1().NetworkPolicies(p.Namespace)
		switch {
		case !there:
			_, err := api.Create(ctx, &p, metav1.CreateOptions{FieldManager: manager})
			keep(err)
		case !reflect.DeepEqual(old.Spec, p.Spec) || !maps.Equal(old.Annotations, p.Annotations):
			old.Spec, old.Annotations, old.OwnerReferences = p.Spec, p.Annotations, p.OwnerReferences
			_, err := api.Update(ctx, &old, metav1.UpdateOptions{FieldManager: manager})
			keep(err)
		}
	}
	for key, p := range mine {
		if _, wanted := want[key]; !wanted {
			keep(s.api.NetworkingV1().NetworkPolicies(p.Namespace).Delete(ctx, p.Name, metav1.DeleteOptions{}))
		}
	}
	return first
}

// learn reprend les adresses notées sur les règles, après un arrêt de l'agent.
func (g *guard) learn(mine map[string]netv1.NetworkPolicy) {
	if g.seen != nil {
		return
	}
	g.seen = map[string]map[string]time.Time{}
	for _, p := range mine {
		var found map[string][]string
		_ = json.Unmarshal([]byte(p.Annotations[markFound]), &found)
		for h, list := range found {
			g.note([]string{h}, map[string][]string{h: list}, time.Now())
		}
	}
}

func (g *guard) note(hosts []string, found map[string][]string, now time.Time) {
	for _, h := range hosts {
		if g.seen[h] == nil {
			g.seen[h] = map[string]time.Time{}
		}
		for _, ip := range found[h] {
			g.seen[h][ip] = now
		}
		maps.DeleteFunc(g.seen[h], func(_ string, at time.Time) bool { return now.Sub(at) > remember })
	}
}

// SetInternet note le choix sur le service, puis pose la règle. Ses pods ne
// sont pas relancés.
func (r *Reader) SetInternet(ctx context.Context, o core.InternetOrder) error {
	allow, err := core.CheckOutlets(o.Allow)
	if err != nil {
		return err
	}
	return r.mark(ctx, o.Service, markInternet, o.Cut, core.Internet{Cut: true, Allow: allow})
}

func (r *Reader) SetCallers(ctx context.Context, o core.CallersOrder) error {
	for i, c := range o.List {
		if c.Service == "" {
			continue
		}
		if ns, name, ok := strings.Cut(c.Service, "/"); !ok || ns == "" || name == "" {
			return core.Refusal("« " + c.Service + " » n'est pas un service de Kubernetes.")
		}
		if o.List[i].Ports == nil {
			o.List[i].Ports = []int{}
		}
	}
	return r.mark(ctx, o.Service, markCallers, o.Only, core.Callers{Only: true, List: o.List})
}

func (r *Reader) mark(ctx context.Context, id, name string, on bool, v any) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	if l.meta.Annotations[markTrial] != "" {
		return core.Refusal("Cette version à l'essai suit le réglage du service qu'elle remplacera.")
	}
	if on && l.template.Spec.HostNetwork {
		return core.Refusal("Ce service utilise directement le réseau du serveur : les règles de Kubernetes ne s'y appliquent pas.")
	}
	var note any
	if on {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		note = string(raw)
	}
	if err := s.patch(ctx, l, map[string]any{"metadata": map[string]any{"annotations": map[string]any{name: note}}}); err != nil {
		return refusalOf(err)
	}
	next, err := s.read(ctx)
	if err != nil {
		return refusalOf(err)
	}
	if on && name == markCallers && len(next.nets) == 0 {
		_ = s.patch(ctx, l, map[string]any{"metadata": map[string]any{"annotations": map[string]any{name: nil}}})
		return core.Refusal("Ce cluster ne dit pas quelles adresses ont ses pods : Nexora ne peut pas y distinguer vos services.")
	}
	defer s.soon()
	s.guard.mu.Lock()
	defer s.guard.mu.Unlock()
	have, err := s.api.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return refusalOf(err)
	}
	return refusalOf(r.settle(ctx, s, &next, have.Items))
}
