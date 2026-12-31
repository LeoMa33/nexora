package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// NetworkID désigne le réseau unique d'un cluster : tous les pods s'y joignent.
	NetworkID   = "kubernetes0cluster"
	networkName = "Kubernetes"
	maxTasks    = 12
	revision    = "deployment.kubernetes.io/revision"
	mainMark    = "kubectl.kubernetes.io/default-container"
)

// load est un objet qui fait tourner des pods, quel que soit son type.
type load struct {
	kind, ns, name string
	uid            types.UID
	meta           metav1.ObjectMeta
	template       corev1.PodTemplateSpec
	selector       string
	container      string // celui que Nexora montre
	desired        int
	completed      int
	updating       bool
	stalled        string // raison donnée quand un déploiement n'avance plus
	mode           string
	cut            string // pourquoi une relance coupe, le cas échéant
	task           *core.Task
}

func (l load) id() string { return idOf(l.uid) }

func idOf(uid types.UID) string { return strings.ReplaceAll(string(uid), "-", "") }

// place donne le nom complet d'un objet : l'espace de noms y figure toujours,
// deux objets de même nom dans deux espaces sont différents.
func place(ns, name string) string { return ns + "/" + name }

// stackOf est l'espace de noms. « default » est celui de qui n'a rien choisi.
func stackOf(ns string) string {
	if ns == metav1.NamespaceDefault {
		return ""
	}
	return ns
}

func system(ns string) bool {
	return ns == metav1.NamespaceSystem || ns == metav1.NamespacePublic || ns == corev1.NamespaceNodeLease
}

// result est une lecture complète du cluster.
type result struct {
	kube  core.Kube
	loads map[string]load
	pods  map[string]string // service de chaque pod
	// nets sont les adresses des pods, hosts celles des serveurs.
	nets, hosts []string
}

// raw réunit les objets lus en une fois.
type raw struct {
	nodes    *corev1.NodeList
	pods     *corev1.PodList
	services *corev1.ServiceList
	claims   *corev1.PersistentVolumeClaimList
	configs  *corev1.ConfigMapList
	secrets  *metav1.PartialObjectMetadataList
	deploys  *appsv1.DeploymentList
	sets     *appsv1.ReplicaSetList
	states   *appsv1.StatefulSetList
	daemons  *appsv1.DaemonSetList
	jobs     *batchv1.JobList
	crons    *batchv1.CronJobList
	entries  *netv1.IngressList
	version  string
	routes   map[types.UID][]core.Route // par pod de NPM
}

func (s *session) read(ctx context.Context) (result, error) {
	var in raw
	all, any := metav1.NamespaceAll, metav1.ListOptions{}
	// Discovery().ServerVersion() ignore le délai : un cluster figé la bloquerait.
	text, err := s.api.Discovery().RESTClient().Get().AbsPath("/version").DoRaw(ctx)
	if err != nil {
		return result{}, err
	}
	var v struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal(text, &v); err != nil {
		return result{}, err
	}
	in.version = v.GitVersion
	core1, apps := s.api.CoreV1(), s.api.AppsV1()
	err = parallel(
		func() (err error) { in.nodes, err = core1.Nodes().List(ctx, any); return },
		func() (err error) { in.pods, err = core1.Pods(all).List(ctx, any); return },
		func() (err error) { in.services, err = core1.Services(all).List(ctx, any); return },
		func() (err error) { in.claims, err = core1.PersistentVolumeClaims(all).List(ctx, any); return },
		func() (err error) { in.configs, err = core1.ConfigMaps(all).List(ctx, any); return },
		func() (err error) {
			// Les noms seulement : la valeur d'un secret n'est jamais demandée.
			in.secrets, err = s.meta.Resource(secretKind).List(ctx, any)
			return
		},
		func() (err error) { in.deploys, err = apps.Deployments(all).List(ctx, any); return },
		func() (err error) { in.sets, err = apps.ReplicaSets(all).List(ctx, any); return },
		func() (err error) { in.states, err = apps.StatefulSets(all).List(ctx, any); return },
		func() (err error) { in.daemons, err = apps.DaemonSets(all).List(ctx, any); return },
		func() (err error) {
			in.entries, err = s.api.NetworkingV1().Ingresses(all).List(ctx, any)
			return
		},
		func() (err error) { in.jobs, err = s.api.BatchV1().Jobs(all).List(ctx, any); return },
		func() (err error) { in.crons, err = s.api.BatchV1().CronJobs(all).List(ctx, any); return },
	)
	if err != nil {
		return result{}, err
	}
	in.routes = s.routes(ctx, in.pods.Items)
	return assemble(in, time.Now()), nil
}

func parallel(calls ...func() error) error {
	errs := make(chan error, len(calls))
	for _, call := range calls {
		go func() { errs <- call() }()
	}
	var first error
	for range calls {
		if err := <-errs; err != nil && first == nil {
			first = err
		}
	}
	return first
}

// assemble traduit les objets de Kubernetes dans les mots de Nexora.
func assemble(in raw, now time.Time) result {
	out := result{kube: empty(), loads: map[string]load{}, pods: map[string]string{}}
	k := &out.kube
	k.Ready, k.SeenAt, k.Version = true, now, in.version
	k.Networks = append(k.Networks, core.Network{ID: NetworkID, Name: networkName, Driver: "kubernetes", Scope: "kubernetes"})
	for _, n := range in.nodes.Items {
		k.Nodes = append(k.Nodes, mapNode(n))
		out.place(n)
	}
	configs := map[string]map[string]string{}
	for _, c := range in.configs.Items {
		configs[place(c.Namespace, c.Name)] = c.Data
		if !system(c.Namespace) && c.Name != "kube-root-ca.crt" && !strings.HasPrefix(c.Name, movePart) && c.Annotations[markOriginal] == "" {
			x := sealed(c.ObjectMeta)
			x.Keys, x.Version = sortedKeys(c.Data), mapVersion(c)
			k.Configs = append(k.Configs, x)
		}
	}
	for _, s := range in.secrets.Items {
		// Ceux que Kubernetes ou Helm tiennent pour eux-mêmes ne se règlent pas.
		if system(s.Namespace) || s.Annotations[corev1.ServiceAccountNameKey] != "" || s.Labels["owner"] == "helm" {
			continue
		}
		x := sealed(s.ObjectMeta)
		x.Keys = keysOf(s.ManagedFields)
		k.Secrets = append(k.Secrets, x)
	}
	for _, c := range in.claims.Items {
		if !system(c.Namespace) {
			class := ""
			if c.Spec.StorageClassName != nil {
				class = *c.Spec.StorageClassName
			}
			k.Volumes = append(k.Volumes, core.Volume{Name: place(c.Namespace, c.Name), Stack: stackOf(c.Namespace), Driver: class, Kube: true})
		}
	}

	loads := loadsOf(in)
	owner := map[types.UID]types.UID{} // objet qui possède un pod, puis son propre propriétaire
	history := map[types.UID][]appsv1.ReplicaSet{}
	for _, s := range in.sets.Items {
		if o := metav1.GetControllerOf(&s); o != nil {
			owner[s.UID] = o.UID
			history[o.UID] = append(history[o.UID], s)
		}
	}
	for _, j := range in.jobs.Items {
		if o := metav1.GetControllerOf(&j); o != nil {
			owner[j.UID] = o.UID
		}
	}
	pods := map[types.UID][]corev1.Pod{}
	for _, p := range in.pods.Items {
		o := p.UID
		if c := metav1.GetControllerOf(&p); c != nil {
			o = cmp.Or(owner[c.UID], c.UID)
		}
		pods[o] = append(pods[o], p)
	}

	k.Moves = movesOf(in.configs.Items)
	tried := map[string]bool{}
	for _, m := range k.Moves {
		for _, x := range m.Services {
			tried[x.To] = m.Trying()
		}
	}
	open := fronted(in.services.Items)
	sources := []core.LinkSource{}
	for _, l := range loads {
		mine := pods[l.uid]
		svc := mapLoad(l, mine, now)
		if system(l.ns) {
			if svc.State == core.StateDone {
				continue // une préparation finie n'est plus un composant
			}
			k.System = append(k.System, core.KubePart{Name: l.name, State: svc.State, Issue: svc.Issue})
			continue
		}
		out.loads[svc.ID] = l
		for _, p := range mine {
			out.pods[string(p.UID)] = svc.ID
			if tried[svc.ID] {
				continue // une copie à l'essai ne reçoit pas de visiteur
			}
			for _, x := range in.routes[p.UID] {
				x.From = svc.ID
				k.Routes = append(k.Routes, x)
			}
		}
		svc.Releases, svc.Previous = releases(history[l.uid])
		src := core.LinkSource{ID: svc.ID, Stack: svc.Stack, Names: map[string][]string{}, Known: []string{}}
		if !l.template.Spec.HostNetwork {
			svc.Networks = append(svc.Networks, NetworkID)
		}
		src.Names["cluster"], src.Names["ns:"+l.ns] = []string{}, []string{}
		for _, s := range in.services.Items {
			if s.Namespace != l.ns || !picks(s, l.template.Labels) {
				continue
			}
			svc.Ports = append(svc.Ports, portsOf(s)...)
			k.Sites = append(k.Sites, spotsOf(svc.ID, s, in.entries, open)...)
			k.Doors = append(k.Doors, doorsOf(svc.ID, l, s)...)
			// Le nom court ne marche que dans le même espace de noms.
			short, full := address(s)
			src.Names["ns:"+l.ns] = append(src.Names["ns:"+l.ns], short)
			src.Names["cluster"] = append(src.Names["cluster"], full...)
		}
		// Joindre le nom court d'un autre espace échoue : c'est un appel impossible.
		src.Known = append(append(src.Known, src.Names["ns:"+l.ns]...), src.Names["cluster"]...)
		svc.Env, src.Env = envOf(l, configs)
		k.Services = append(k.Services, svc)
		sources = append(sources, src)
	}
	first := map[string]time.Time{} // démarrage du plus ancien pod de chaque service
	for _, l := range loads {
		for _, p := range pods[l.uid] {
			if at := started(p); !at.IsZero() && p.DeletionTimestamp == nil && (first[l.id()].IsZero() || at.Before(first[l.id()])) {
				first[l.id()] = at
			}
		}
	}
	for i, x := range k.Secrets {
		k.Secrets[i].Outdated = outdated(x.UpdatedAt, x.Name, k.Services, first, func(s core.Service) []core.FileRef { return s.Secrets })
	}
	for i, x := range k.Configs {
		// D'autres outils écrivent sans cesse dans leurs fichiers : ne suivre que ceux modifiés d'ici.
		if x.Version > 1 {
			k.Configs[i].Outdated = outdated(x.UpdatedAt, x.Name, k.Services, first, func(s core.Service) []core.FileRef { return s.Configs })
		}
	}
	k.Passages = passages(in.services.Items)
	for _, p := range k.Passages {
		for _, s := range in.services.Items {
			if place(s.Namespace, s.Name) == p.ID {
				short, full := address(s)
				sources = append(sources, core.LinkSource{ID: core.PassageLink(p.ID), Stack: stackOf(s.Namespace),
					Names: map[string][]string{"ns:" + s.Namespace: {short}, "cluster": full}, Known: append([]string{short}, full...)})
			}
		}
	}
	core.FillCalls(k.Services, sources)
	k.Links, k.Missed = core.InferLinks(sources)
	k.Links, k.Missed = core.AddRoutes(k.Links, k.Missed, k.Routes, sources, nil)
	k.Directory = sources
	fillRules(&out)
	sortAll(k)
	return out
}

func sortAll(k *core.Kube) {
	slices.SortFunc(k.Services, func(a, b core.Service) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(k.Volumes, func(a, b core.Volume) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(k.Doors, func(a, b core.KubeDoor) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Port, b.Port))
	})
	slices.SortFunc(k.Sites, func(a, b core.KubeSpot) int {
		return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Service, b.Service))
	})
	k.Sites = slices.Compact(k.Sites)
	slices.SortFunc(k.Passages, func(a, b core.Passage) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(k.Nodes, func(a, b core.KubeNode) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(k.System, func(a, b core.KubePart) int { return cmp.Compare(a.Name, b.Name) })
	byName := func(a, b core.Sealed) int { return cmp.Compare(a.Name, b.Name) }
	slices.SortFunc(k.Secrets, byName)
	slices.SortFunc(k.Configs, byName)
}

// fronted dit si un composant du cluster tient un port du web : sans lui, les
// domaines réglés dans Kubernetes ne reçoivent personne.
func fronted(services []corev1.Service) bool {
	return slices.ContainsFunc(services, func(s corev1.Service) bool {
		return system(s.Namespace) && s.Spec.Type == corev1.ServiceTypeLoadBalancer && len(s.Status.LoadBalancer.Ingress) > 0 &&
			slices.ContainsFunc(s.Spec.Ports, func(p corev1.ServicePort) bool { return p.Port == 80 || p.Port == 443 })
	})
}

// spotsOf liste les domaines qui mènent à une adresse interne.
func spotsOf(id string, s corev1.Service, all *netv1.IngressList, open bool) []core.KubeSpot {
	out := []core.KubeSpot{}
	if all == nil {
		return out
	}
	for _, x := range all.Items {
		if x.Namespace != s.Namespace {
			continue
		}
		for _, r := range x.Spec.Rules {
			if r.HTTP == nil || r.Host == "" {
				continue
			}
			spot := core.KubeSpot{Service: id, Host: r.Host, Open: open}
			if !slices.Contains(out, spot) && slices.ContainsFunc(r.HTTP.Paths, func(p netv1.HTTPIngressPath) bool {
				return p.Backend.Service != nil && p.Backend.Service.Name == s.Name
			}) {
				out = append(out, spot)
			}
		}
	}
	return out
}

func sealed(m metav1.ObjectMeta) core.Sealed {
	at := m.CreationTimestamp.Time
	updated := at
	for _, f := range m.ManagedFields {
		if f.Time != nil && f.Time.After(updated) {
			updated = f.Time.Time
		}
	}
	return core.Sealed{ID: idOf(m.UID), Name: place(m.Namespace, m.Name), Stack: stackOf(m.Namespace), CreatedAt: at, UpdatedAt: updated, Outdated: []string{}, Kube: true}
}

func mapNode(n corev1.Node) core.KubeNode {
	out := core.KubeNode{Name: n.Name, Version: n.Status.NodeInfo.KubeletVersion, CPUs: int(n.Status.Capacity.Cpu().Value()), MemoryBytes: n.Status.Capacity.Memory().Value()}
	_, out.Control = n.Labels["node-role.kubernetes.io/control-plane"]
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			out.Ready = c.Status == corev1.ConditionTrue
		}
	}
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP && out.Address == "" {
			out.Address = a.Address
		}
	}
	return out
}

func loadsOf(in raw) []load {
	out := []load{}
	add := func(kind string, m metav1.ObjectMeta, t corev1.PodTemplateSpec, sel *metav1.LabelSelector, l load) {
		l.kind, l.ns, l.name, l.uid, l.meta, l.template = kind, m.Namespace, m.Name, m.UID, m, t
		if s, err := metav1.LabelSelectorAsSelector(sel); err == nil {
			l.selector = s.String()
		}
		l.container = mainContainer(t).Name
		out = append(out, l)
	}
	count := func(n *int32) int {
		if n == nil {
			return 1
		}
		return int(*n)
	}
	for _, d := range in.deploys.Items {
		l := load{mode: "replicated", desired: count(d.Spec.Replicas)}
		l.updating = d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedReplicas < int32(l.desired) || d.Status.Replicas > d.Status.UpdatedReplicas
		for _, c := range d.Status.Conditions {
			if c.Type == appsv1.DeploymentProgressing && c.Reason == "ProgressDeadlineExceeded" {
				l.stalled, l.updating = "Le déploiement n'avance plus depuis 10 minutes.", false
			}
			if c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue {
				l.stalled, l.updating = c.Message, false
			}
		}
		if d.Spec.Strategy.Type == appsv1.RecreateDeploymentStrategyType {
			l.cut = "Ce déploiement est réglé pour arrêter l'ancienne version avant de lancer la nouvelle."
		}
		add("Deployment", d.ObjectMeta, d.Spec.Template, d.Spec.Selector, l)
	}
	for _, d := range in.states.Items {
		l := load{mode: "stateful", desired: count(d.Spec.Replicas), cut: "Chaque réplique a une identité fixe : elle s'arrête avant d'être remplacée."}
		l.updating = d.Status.ObservedGeneration < d.Generation || (d.Status.UpdateRevision != d.Status.CurrentRevision && d.Status.UpdatedReplicas < int32(l.desired))
		add("StatefulSet", d.ObjectMeta, d.Spec.Template, d.Spec.Selector, l)
	}
	for _, d := range in.daemons.Items {
		l := load{mode: "global", desired: int(d.Status.DesiredNumberScheduled), cut: "Une seule copie tourne par serveur : elle s'arrête avant d'être remplacée."}
		l.updating = d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedNumberScheduled < d.Status.DesiredNumberScheduled
		add("DaemonSet", d.ObjectMeta, d.Spec.Template, d.Spec.Selector, l)
	}
	for _, j := range in.jobs.Items {
		// Les passages d'une tâche planifiée ne sont pas des services.
		if metav1.GetControllerOf(&j) == nil {
			add("Job", j.ObjectMeta, j.Spec.Template, j.Spec.Selector, load{mode: "replicated-job", desired: count(j.Spec.Completions), completed: int(j.Status.Succeeded), task: jobTask(j, in.pods.Items)})
		}
	}
	if in.crons != nil {
		for _, c := range in.crons.Items {
			mine := []batchv1.Job{}
			for _, j := range in.jobs.Items {
				if o := metav1.GetControllerOf(&j); o != nil && o.UID == c.UID {
					mine = append(mine, j)
				}
			}
			t := c.Spec.JobTemplate.Spec.Template
			add("CronJob", c.ObjectMeta, t, &metav1.LabelSelector{MatchLabels: t.Labels}, load{mode: "replicated-job", desired: 1, task: cronTask(c, mine, in.pods.Items, time.Now())})
		}
	}
	for _, p := range in.pods.Items {
		if metav1.GetControllerOf(&p) == nil {
			add("Pod", p.ObjectMeta, corev1.PodTemplateSpec{ObjectMeta: p.ObjectMeta, Spec: p.Spec}, &metav1.LabelSelector{MatchLabels: p.Labels}, load{mode: "pod", desired: 1})
		}
	}
	return out
}

func mainContainer(t corev1.PodTemplateSpec) corev1.Container {
	name := t.Annotations[mainMark]
	for _, c := range t.Spec.Containers {
		if c.Name == name {
			return c
		}
	}
	if len(t.Spec.Containers) == 0 {
		return corev1.Container{}
	}
	return t.Spec.Containers[0]
}

func picks(s corev1.Service, pod map[string]string) bool {
	return len(s.Spec.Selector) > 0 && labels.SelectorFromSet(s.Spec.Selector).Matches(labels.Set(pod))
}

// portsOf liste les ports d'un service. Seul un NodePort s'ouvre sur le serveur.
func portsOf(s corev1.Service) []core.Port {
	out := []core.Port{}
	for _, p := range s.Spec.Ports {
		x := core.Port{Target: int(p.Port), Protocol: strings.ToLower(string(p.Protocol)), Mode: "cluster"}
		if p.NodePort > 0 {
			x.Published, x.Mode = int(p.NodePort), "node"
		}
		out = append(out, x)
		// Un répartiteur ouvre en plus le port lui-même.
		if len(s.Status.LoadBalancer.Ingress) > 0 {
			out = append(out, core.Port{Target: int(p.Port), Published: int(p.Port), Protocol: x.Protocol, Mode: "balancer"})
		}
	}
	return out
}

func envOf(l load, configs map[string]map[string]string) (shown []core.EnvVar, full []string) {
	shown, full = []core.EnvVar{}, []string{}
	put := func(name, value string) {
		shown = append(shown, core.ParseEnv(name+"="+value))
		full = append(full, name+"="+value)
	}
	c := mainContainer(l.template)
	for _, from := range c.EnvFrom {
		if m := from.ConfigMapRef; m != nil {
			data := configs[place(l.ns, m.Name)]
			for _, name := range sortedKeys(data) {
				put(from.Prefix+name, data[name])
			}
		}
	}
	for _, e := range c.Env {
		switch v := e.ValueFrom; {
		case v == nil:
			put(e.Name, e.Value)
		case v.ConfigMapKeyRef != nil:
			put(e.Name, configs[place(l.ns, v.ConfigMapKeyRef.Name)][v.ConfigMapKeyRef.Key])
		case v.SecretKeyRef != nil:
			shown = append(shown, core.EnvVar{Name: e.Name, Hidden: true, From: origin(e)})
		case v.FieldRef != nil:
			shown = append(shown, core.EnvVar{Name: e.Name, Value: "(" + v.FieldRef.FieldPath + ")"})
		default:
			shown = append(shown, core.EnvVar{Name: e.Name, Value: "(donnée par Kubernetes)"})
		}
	}
	return shown, full
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func mapLoad(l load, pods []corev1.Pod, now time.Time) core.Service {
	c := mainContainer(l.template)
	out := core.Service{
		ID: l.id(), Name: place(l.ns, l.name), ShortName: l.name, Stack: stackOf(l.ns), Orchestrator: core.KindKubernetes,
		Mode: l.mode, Desired: l.desired, CreatedAt: l.meta.CreationTimestamp.Time, UpdatedAt: sealed(l.meta).UpdatedAt,
		Ports: []core.Port{}, Networks: []string{}, Mounts: []core.Mount{}, Env: []core.EnvVar{}, Secrets: []core.FileRef{},
		Configs: []core.FileRef{}, Constraints: []string{}, Tasks: []core.ServiceTask{}, Lost: []core.Lost{}, Releases: []core.Release{}, Exposes: []int{},
		Closed: "Tous les services d'un cluster Kubernetes partagent déjà un réseau.",
	}
	out.Image, out.Digest, _ = strings.Cut(c.Image, "@")
	out.Limits = amounts(c.Resources.Limits)
	if s := c.SecurityContext; s != nil {
		out.Hardened = s.AllowPrivilegeEscalation != nil && !*s.AllowPrivilegeEscalation
		out.Privileged = s.Privileged != nil && *s.Privileged
	}
	for _, p := range c.Ports {
		out.Exposes = append(out.Exposes, int(p.ContainerPort))
		if p.HostPort > 0 {
			out.Ports = append(out.Ports, core.Port{Target: int(p.ContainerPort), Published: int(p.HostPort), Protocol: strings.ToLower(string(p.Protocol)), Mode: "host", Address: p.HostIP, Local: strings.HasPrefix(p.HostIP, "127.")})
		}
	}
	for _, k := range sortedKeys(l.template.Spec.NodeSelector) {
		out.Constraints = append(out.Constraints, k+"=="+l.template.Spec.NodeSelector[k])
	}
	mounts(l, c, &out)
	out.Trial = trialOf(l.meta.Annotations)
	switch {
	case l.cut != "":
		out.Relaunch = core.RelaunchPlan{Mode: core.RelaunchCut, Reason: l.cut}
	case c.ReadinessProbe != nil:
		out.Relaunch.Mode = core.RelaunchSmooth
	default:
		out.Relaunch.Mode = core.RelaunchBrief
	}
	state(l, pods, now, &out)
	if out.Task = l.task; out.Task != nil {
		out.State, out.Issue = out.Task.State(out.Tasks)
	}
	return out
}

func mounts(l load, c corev1.Container, out *core.Service) {
	volumes := map[string]corev1.Volume{}
	for _, v := range l.template.Spec.Volumes {
		volumes[v.Name] = v
	}
	for _, m := range c.VolumeMounts {
		target := m.MountPath
		if m.SubPath != "" {
			target += " (" + m.SubPath + ")"
		}
		switch v := volumes[m.Name]; {
		case v.PersistentVolumeClaim != nil:
			out.Mounts = append(out.Mounts, core.Mount{Type: "volume", Source: place(l.ns, v.PersistentVolumeClaim.ClaimName), Target: target, ReadOnly: m.ReadOnly})
		case v.HostPath != nil:
			out.Mounts = append(out.Mounts, core.Mount{Type: "bind", Source: v.HostPath.Path, Target: target, ReadOnly: m.ReadOnly})
		case v.EmptyDir != nil:
			out.Mounts = append(out.Mounts, core.Mount{Type: "tmpfs", Target: target, ReadOnly: m.ReadOnly})
		case v.Secret != nil:
			out.Secrets = append(out.Secrets, core.FileRef{Name: place(l.ns, v.Secret.SecretName), Path: target})
		case v.ConfigMap != nil:
			out.Configs = append(out.Configs, core.FileRef{Name: place(l.ns, v.ConfigMap.Name), Path: target})
		default:
			// Une réplique à identité fixe a son propre volume, créé avec elle.
			out.Mounts = append(out.Mounts, core.Mount{Type: "volume", Source: place(l.ns, m.Name+"-"+l.name+"-0"), Target: target, ReadOnly: m.ReadOnly})
		}
	}
	// Une variable qui vient d'un secret est aussi un usage de ce secret.
	use := func(list *[]core.FileRef, name, path string) {
		if name = place(l.ns, name); !slices.ContainsFunc(*list, func(f core.FileRef) bool { return f.Name == name }) {
			*list = append(*list, core.FileRef{Name: name, Path: path})
		}
	}
	for _, e := range c.Env {
		if v := e.ValueFrom; v != nil && v.SecretKeyRef != nil {
			use(&out.Secrets, v.SecretKeyRef.Name, "variable "+e.Name)
		} else if v != nil && v.ConfigMapKeyRef != nil {
			use(&out.Configs, v.ConfigMapKeyRef.Name, "variable "+e.Name)
		}
	}
	for _, e := range c.EnvFrom {
		if e.SecretRef != nil {
			use(&out.Secrets, e.SecretRef.Name, "variables")
		} else if e.ConfigMapRef != nil {
			use(&out.Configs, e.ConfigMapRef.Name, "variables")
		}
	}
}

// state résume les pods d'un service avec les mêmes règles que pour Swarm.
func state(l load, pods []corev1.Pod, now time.Time, out *core.Service) {
	replicas := core.Replicas{Desired: l.desired, Completed: l.completed, Job: l.mode == "replicated-job", Updating: l.updating}
	slices.SortFunc(pods, func(a, b corev1.Pod) int {
		return cmp.Or(b.CreationTimestamp.Compare(a.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	reason := ""
	for i, p := range pods {
		if p.DeletionTimestamp != nil {
			continue
		}
		t := podTask(p)
		t.Slot = i + 1
		switch t.State {
		case "running":
			out.Running++
		case "failed", "rejected":
			replicas.Failures = append(replicas.Failures, t.Since)
		case "preparing", "starting", "pending":
			if t.Error == "" {
				replicas.Launching++
			}
		}
		if start := started(p); start.After(replicas.LastStart) {
			replicas.LastStart = start
		}
		for _, at := range crashes(p) {
			replicas.Failures = append(replicas.Failures, at)
		}
		if reason == "" {
			reason = t.Error
		}
		if len(out.Tasks) < maxTasks {
			out.Tasks = append(out.Tasks, t)
		}
	}
	if reason == "" {
		reason = l.stalled // « n'avance plus » ne sert que si aucun pod ne dit pourquoi
	}
	replicas.Running = out.Running
	// Une mise à jour dont les nouveaux pods échouent n'est plus « en cours ».
	if replicas.Updating && reason != "" {
		replicas.Updating = false
		if out.Running >= l.desired && l.desired > 0 {
			out.State, out.Issue = core.StateDegraded, reason
			return
		}
	}
	out.State = replicas.Evaluate(now)
	if out.State != core.StateOK && out.State != core.StateStopped && out.State != core.StateDone {
		out.Issue = reason
	}
}

func started(p corev1.Pod) time.Time {
	for _, c := range p.Status.ContainerStatuses {
		if c.State.Running != nil {
			return c.State.Running.StartedAt.Time
		}
	}
	return time.Time{}
}

// crashes rend la date du dernier arrêt, répétée si le conteneur a redémarré
// plusieurs fois : Kubernetes ne garde que le dernier.
func crashes(p corev1.Pod) []time.Time {
	out := []time.Time{}
	for _, c := range p.Status.ContainerStatuses {
		if end := c.LastTerminationState.Terminated; end != nil {
			for range min(int(c.RestartCount), 3) {
				out = append(out, end.FinishedAt.Time)
			}
		}
	}
	return out
}

// podTask traduit l'état d'un pod, et la raison quand il ne tourne pas.
func podTask(p corev1.Pod) core.ServiceTask {
	t := core.ServiceTask{ID: p.Name, NodeID: p.Spec.NodeName, State: "pending", Since: p.CreationTimestamp.Time}
	switch p.Status.Phase {
	case corev1.PodSucceeded:
		t.State = "complete"
		return t
	case corev1.PodFailed:
		t.State, t.Error = "failed", cmp.Or(p.Status.Message, p.Status.Reason, ending(p))
		return t
	case corev1.PodPending:
		if p.Spec.NodeName != "" {
			t.State = "preparing"
		}
	}
	for _, c := range p.Status.Conditions {
		switch {
		case c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue:
			t.State, t.Since = "running", c.LastTransitionTime.Time
			return t
		case c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse:
			t.Error = "Aucun serveur ne peut l'accueillir : " + c.Message
		}
	}
	all := append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...)
	for _, c := range all {
		switch {
		case c.State.Waiting != nil:
			if text := waiting(c); text != "" {
				t.State, t.Error = "rejected", text
				return t
			}
		case c.State.Terminated != nil && c.State.Terminated.ExitCode != 0:
			t.State, t.Error, t.Since = "failed", exit(c.State.Terminated), c.State.Terminated.FinishedAt.Time
			return t
		case c.State.Running != nil && !c.Ready && p.Status.Phase == corev1.PodRunning:
			t.State, t.Since = "starting", c.State.Running.StartedAt.Time
		}
	}
	return t
}

// waiting explique ce qu'un conteneur attend. Une attente normale ne dit rien.
func waiting(c corev1.ContainerStatus) string {
	w := c.State.Waiting
	switch w.Reason {
	case "", "ContainerCreating", "PodInitializing":
		return ""
	case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull":
		return "Image introuvable ou refusée par son registre : " + c.Image
	case "CrashLoopBackOff":
		if end := c.LastTerminationState.Terminated; end != nil {
			return "Il s'arrête en boucle. " + exit(end)
		}
		return "Il s'arrête en boucle."
	case "CreateContainerConfigError":
		return "Un secret ou une configuration manque : " + w.Message
	}
	return strings.TrimSpace(w.Reason + " " + w.Message)
}

func exit(e *corev1.ContainerStateTerminated) string {
	if e.Reason == "OOMKilled" {
		return "Il a dépassé sa limite de mémoire."
	}
	text := fmt.Sprintf("Il s'est arrêté avec le code %d.", e.ExitCode)
	if e.Message != "" {
		text += " " + strings.TrimSpace(e.Message)
	}
	return text
}

func ending(p corev1.Pod) string {
	for _, c := range p.Status.ContainerStatuses {
		if c.State.Terminated != nil {
			return exit(c.State.Terminated)
		}
	}
	return ""
}

// releases lit l'historique que Kubernetes garde pour un déploiement.
func releases(sets []appsv1.ReplicaSet) (list []core.Release, previous string) {
	slices.SortFunc(sets, func(a, b appsv1.ReplicaSet) int { return cmp.Compare(number(b), number(a)) })
	list = []core.Release{}
	for i, s := range sets {
		image, digest, _ := strings.Cut(mainContainer(s.Spec.Template).Image, "@")
		if i == 1 {
			previous = image
		}
		if len(list) == 0 || list[len(list)-1].Image != image {
			list = append(list, core.Release{Image: image, Digest: digest, At: s.CreationTimestamp.Time})
		}
	}
	return list, previous
}
