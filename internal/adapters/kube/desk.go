package kube

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	autov2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	ruleName    = "nexora" // nom des plafonds posés par Nexora
	markAccount = "nexora.io/acces"
	markRight   = "nexora.io/droit"
	markUntil   = "nexora.io/jusqu-au"
	accountPart = "nexora-acces-"
	helmOwner   = "owner=helm"
	helmGroup   = "helm.cattle.io"
)

var chartKind = schema.GroupVersionResource{Group: helmGroup, Version: "v1", Resource: "helmcharts"}

func newLines(text string) *bufio.Reader { return bufio.NewReader(strings.NewReader(text)) }

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return nil
	}
}

// AskDesk répond aux demandes propres à Kubernetes. Toute demande absente de
// cette liste est refusée.
func (r *Reader) AskDesk(ctx context.Context, a core.DeskAsk) (core.DeskSaid, error) {
	var out core.DeskSaid
	s, err := r.current()
	if err != nil {
		return out, err
	}
	switch a.Do {
	case core.DeskSee:
		if out.Desk, err = s.desk(ctx); err == nil {
			for id, l := range r.snapshot(s) {
				for i, h := range out.Desk.Scalers {
					if h.Target == place(l.ns, l.name) && h.Kind == l.kind {
						out.Desk.Scalers[i].Service = id
					}
				}
			}
		}
	case core.DeskKinds:
		out.Kinds, err = s.kinds()
	case core.DeskList:
		out.Things, err = s.things(ctx, a.Ref)
	case core.DeskRead:
		out.Paper, err = s.paper(ctx, a.Ref)
	case core.DeskReview:
		out.Review, err = s.review(ctx, a.Sheet.Text)
	case core.DeskApply:
		err = s.apply(ctx, a.Sheet)
	case core.DeskDrop:
		err = s.drop(ctx, a.Ref)
	case core.DeskScale:
		err = r.autoscale(ctx, a.Scaler)
	case core.DeskUnscale:
		err = r.unscale(ctx, a.Ref.Name)
	case core.DeskChart:
		err = s.saveChart(ctx, a.Chart)
	case core.DeskChartValues:
		out.Paper, err = s.chartValues(ctx, a.Ref.Name)
	case core.DeskChartDrop:
		err = s.chart().Delete(ctx, a.Ref.Name, metav1.DeleteOptions{})
	case core.DeskEntry:
		err = s.saveEntry(ctx, a.Entry)
	case core.DeskEntryDrop:
		err = s.api.NetworkingV1().Ingresses(a.Ref.Space).Delete(ctx, a.Ref.Name, metav1.DeleteOptions{})
	case core.DeskSpace:
		_, err = s.api.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: a.Ref.Name, Labels: owned(nil)}}, create)
	case core.DeskQuota:
		err = s.saveQuota(ctx, a.Quota)
	case core.DeskQuotaDrop:
		err = s.dropQuota(ctx, a.Ref.Space)
	case core.DeskAccount:
		out.Pass, err = s.saveAccount(ctx, a.Account)
	case core.DeskAccountDrop:
		err = s.dropAccount(ctx, a.Ref.Space, a.Ref.Name)
	default:
		err = core.Refusal("Demande inconnue.")
	}
	if err == nil && a.Do != core.DeskSee {
		s.soon()
	}
	return out, refusalOf(err)
}

func (s *session) desk(ctx context.Context) (*core.KubeDesk, error) {
	all, any := metav1.NamespaceAll, metav1.ListOptions{}
	var (
		spaces   *corev1.NamespaceList
		pods     *corev1.PodList
		quotas   *corev1.ResourceQuotaList
		ranges   *corev1.LimitRangeList
		scalers  *autov2.HorizontalPodAutoscalerList
		entries  *netv1.IngressList
		fronts   *netv1.IngressClassList
		certs    *metav1.PartialObjectMetadataList
		accounts *corev1.ServiceAccountList
		charts   []core.KubeChart
		helm     bool
		metrics  bool
	)
	c := s.api.CoreV1()
	err := parallel(
		func() (err error) { spaces, err = c.Namespaces().List(ctx, any); return },
		func() (err error) { pods, err = c.Pods(all).List(ctx, any); return },
		func() (err error) { quotas, err = c.ResourceQuotas(all).List(ctx, any); return },
		func() (err error) { ranges, err = c.LimitRanges(all).List(ctx, any); return },
		func() (err error) {
			scalers, err = s.api.AutoscalingV2().HorizontalPodAutoscalers(all).List(ctx, any)
			return
		},
		func() (err error) { entries, err = s.api.NetworkingV1().Ingresses(all).List(ctx, any); return },
		func() (err error) { fronts, err = s.api.NetworkingV1().IngressClasses().List(ctx, any); return },
		func() (err error) {
			certs, err = s.meta.Resource(secretKind).List(ctx, metav1.ListOptions{FieldSelector: "type=" + string(corev1.SecretTypeTLS)})
			return
		},
		func() (err error) {
			accounts, err = c.ServiceAccounts(all).List(ctx, metav1.ListOptions{LabelSelector: markAccount})
			return
		},
		func() (err error) { charts, helm, err = s.charts(ctx); return },
		func() error {
			groups, err := s.disco.ServerGroups()
			if err != nil {
				return err
			}
			metrics = slices.ContainsFunc(groups.Groups, func(g metav1.APIGroup) bool { return g.Name == "metrics.k8s.io" })
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	out := &core.KubeDesk{Spaces: []core.KubeSpace{}, Scalers: []core.KubeScaler{}, Charts: charts, Entries: []core.KubeEntry{},
		Accounts: []core.KubeAccount{}, Helm: helm, Metrics: metrics, Fronts: []string{}, Certs: []core.KubeThing{}}
	for _, n := range spaces.Items {
		x := core.KubeSpace{Name: n.Name, System: system(n.Name), Others: []string{}, Uses: []core.KubeUsage{}}
		for _, p := range pods.Items {
			if p.Namespace == n.Name && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
				x.Pods++
			}
		}
		for _, q := range quotas.Items {
			if q.Namespace != n.Name {
				continue
			}
			if q.Name != ruleName || q.Labels[markOwner] != manager {
				x.Others = append(x.Others, q.Name)
				continue
			}
			x.Quota, x.Uses = quotaOf(q, ranges.Items)
		}
		out.Spaces = append(out.Spaces, x)
	}
	for _, h := range scalers.Items {
		out.Scalers = append(out.Scalers, s.scalerOf(h))
	}
	for _, e := range entries.Items {
		out.Entries = append(out.Entries, entryOf(e))
	}
	for _, f := range fronts.Items {
		out.Fronts = append(out.Fronts, f.Name)
	}
	for _, x := range certs.Items {
		if !system(x.Namespace) {
			out.Certs = append(out.Certs, core.KubeThing{Space: x.Namespace, Name: x.Name, CreatedAt: x.CreationTimestamp.Time})
		}
	}
	for _, a := range accounts.Items {
		until, _ := time.Parse(time.RFC3339, a.Annotations[markUntil])
		x := core.KubeAccount{Name: a.Labels[markAccount], Space: a.Namespace, Right: a.Annotations[markRight], Until: until}
		if system(a.Namespace) {
			x.Space = ""
		}
		out.Accounts = append(out.Accounts, x)
	}
	return out, nil
}

// --- Montée en charge ---

func (s *session) scalerOf(h autov2.HorizontalPodAutoscaler) core.KubeScaler {
	ref := h.Spec.ScaleTargetRef
	out := core.KubeScaler{Space: h.Namespace, Name: h.Name, Target: place(h.Namespace, ref.Name), Kind: ref.Kind, Min: 1, Max: int(h.Spec.MaxReplicas), Running: int(h.Status.CurrentReplicas), Wanted: int(h.Status.DesiredReplicas)}
	if h.Spec.MinReplicas != nil {
		out.Min = int(*h.Spec.MinReplicas)
	}
	for _, m := range h.Spec.Metrics {
		if m.Type != autov2.ResourceMetricSourceType || m.Resource == nil || m.Resource.Target.AverageUtilization == nil {
			out.Custom = true
			continue
		}
		n := int(*m.Resource.Target.AverageUtilization)
		switch m.Resource.Name {
		case corev1.ResourceCPU:
			out.CPU = n
		case corev1.ResourceMemory:
			out.Memory = n
		}
	}
	for _, m := range h.Status.CurrentMetrics {
		if m.Resource == nil || m.Resource.Current.AverageUtilization == nil {
			continue
		}
		n := int(*m.Resource.Current.AverageUtilization)
		switch m.Resource.Name {
		case corev1.ResourceCPU:
			out.CPUNow = n
		case corev1.ResourceMemory:
			out.MemoryNow = n
		}
	}
	for _, c := range h.Status.Conditions {
		if c.Status == corev1.ConditionFalse && (c.Type == autov2.ScalingActive || c.Type == autov2.AbleToScale) {
			switch c.Reason {
			case "FailedGetResourceMetric":
				out.Problem = "Kubernetes n'a pas encore de mesure pour ce service."
			case "ScalingDisabled":
				out.Problem = "En pause : le service est arrêté."
			default:
				out.Problem = c.Message
			}
		}
	}
	return out
}

// scalerFor trouve ce qui règle déjà le nombre de répliques d'un service.
func (s *session) scalerFor(ctx context.Context, l load) (*autov2.HorizontalPodAutoscaler, error) {
	list, err := s.api.AutoscalingV2().HorizontalPodAutoscalers(l.ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i, h := range list.Items {
		if h.Spec.ScaleTargetRef.Kind == l.kind && h.Spec.ScaleTargetRef.Name == l.name {
			return &list.Items[i], nil
		}
	}
	return nil, nil
}

func (r *Reader) autoscale(ctx context.Context, o core.ScalerOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	s, l, err := r.find(o.Service)
	if err != nil {
		return err
	}
	if l.kind != "Deployment" && l.kind != "StatefulSet" {
		return core.Refusal("Kubernetes décide seul du nombre de copies de ce service.")
	}
	groups, err := s.disco.ServerGroups()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(groups.Groups, func(g metav1.APIGroup) bool { return g.Name == "metrics.k8s.io" }) {
		return core.Refusal("Ce cluster ne mesure pas la charge des pods. Il lui faut « metrics-server ».")
	}
	ranges, err := s.api.CoreV1().LimitRanges(l.ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	// Un espace de noms peut donner une part à qui n'en demande pas.
	given := func(name corev1.ResourceName) bool {
		return slices.ContainsFunc(ranges.Items, func(r corev1.LimitRange) bool {
			return slices.ContainsFunc(r.Spec.Limits, func(i corev1.LimitRangeItem) bool {
				return i.Type == corev1.LimitTypeContainer && amount(i.Default[name])+amount(i.DefaultRequest[name]) > 0
			})
		})
	}
	metrics := []autov2.MetricSpec{}
	for _, m := range []struct {
		name  corev1.ResourceName
		value int
		label string
	}{{corev1.ResourceCPU, o.CPU, "de processeur"}, {corev1.ResourceMemory, o.Memory, "de mémoire"}} {
		if m.value == 0 {
			continue
		}
		for _, c := range l.template.Spec.Containers {
			if amount(c.Resources.Requests[m.name]) == 0 && amount(c.Resources.Limits[m.name]) == 0 && !given(m.name) {
				return core.Refusal("Le pourcentage se calcule sur la part réservée au service. Donnez d'abord une limite " + m.label + " à " + c.Name + ", dans ses réglages.")
			}
		}
		n := int32(m.value)
		metrics = append(metrics, autov2.MetricSpec{Type: autov2.ResourceMetricSourceType, Resource: &autov2.ResourceMetricSource{Name: m.name, Target: autov2.MetricTarget{Type: autov2.UtilizationMetricType, AverageUtilization: &n}}})
	}
	was, err := s.scalerFor(ctx, l)
	if err != nil {
		return err
	}
	api, low := s.api.AutoscalingV2().HorizontalPodAutoscalers(l.ns), int32(o.Min)
	if was != nil {
		for _, m := range was.Spec.Metrics {
			if m.Type != autov2.ResourceMetricSourceType {
				metrics = append(metrics, m) // suivie par un autre outil
			}
		}
		was.Spec.MinReplicas, was.Spec.MaxReplicas, was.Spec.Metrics = &low, int32(o.Max), metrics
		_, err = api.Update(ctx, was, update)
		return err
	}
	_, err = api.Create(ctx, &autov2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: l.name, Namespace: l.ns, Labels: owned(nil)},
		Spec: autov2.HorizontalPodAutoscalerSpec{MinReplicas: &low, MaxReplicas: int32(o.Max), Metrics: metrics,
			ScaleTargetRef: autov2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: l.kind, Name: l.name}},
	}, create)
	return err
}

func (r *Reader) unscale(ctx context.Context, id string) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	h, err := s.scalerFor(ctx, l)
	if err != nil {
		return err
	}
	if h == nil {
		return core.ErrNotFound
	}
	return s.api.AutoscalingV2().HorizontalPodAutoscalers(l.ns).Delete(ctx, h.Name, metav1.DeleteOptions{})
}

// --- Applications Helm ---

// Les demandes vivent avec les objets du cluster : le pod qui installe a tous
// les droits et n'a pas à côtoyer vos services.
func (s *session) chart() interface {
	Get(context.Context, string, metav1.GetOptions, ...string) (*unstructured.Unstructured, error)
	Create(context.Context, *unstructured.Unstructured, metav1.CreateOptions, ...string) (*unstructured.Unstructured, error)
	Update(context.Context, *unstructured.Unstructured, metav1.UpdateOptions, ...string) (*unstructured.Unstructured, error)
	Delete(context.Context, string, metav1.DeleteOptions, ...string) error
} {
	return s.dyn.Resource(chartKind).Namespace(metav1.NamespaceSystem)
}

func (s *session) charts(ctx context.Context) ([]core.KubeChart, bool, error) {
	out, helm := []core.KubeChart{}, true
	list, err := s.dyn.Resource(chartKind).List(ctx, metav1.ListOptions{})
	if apierrors.IsNotFound(err) {
		list, helm, err = &unstructured.UnstructuredList{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	releases, err := s.meta.Resource(secretKind).List(ctx, metav1.ListOptions{LabelSelector: helmOwner})
	if err != nil {
		return nil, false, err
	}
	type release struct {
		n     int
		state string
		at    time.Time
	}
	last := map[string]release{}
	for _, x := range releases.Items {
		n, _ := strconv.Atoi(x.Labels["version"])
		if key := place(x.Namespace, x.Labels["name"]); n > last[key].n {
			last[key] = release{n, x.Labels["status"], x.CreationTimestamp.Time}
		}
	}
	for _, x := range list.Items {
		spec, _ := x.Object["spec"].(object)
		text := func(k string) string { v, _ := spec[k].(string); return v }
		c := core.KubeChart{Name: x.GetName(), Space: cmp.Or(text("targetNamespace"), x.GetNamespace()), Chart: text("chart"), Repo: text("repo"), Version: text("version"), State: "working"}
		key := place(c.Space, c.Name)
		l := last[key]
		delete(last, key)
		if system(c.Space) && x.GetLabels()[markOwner] != manager {
			continue // K3s installe ainsi ses propres composants
		}
		c.Release, c.UpdatedAt = l.n, l.at
		c.State, c.Problem = s.chartState(ctx, x)
		out = append(out, c)
	}
	for key, l := range last {
		ns, name, _ := strings.Cut(key, "/")
		if system(ns) {
			continue
		}
		c := core.KubeChart{Name: name, Space: ns, State: "ready", Outside: true, Release: l.n, UpdatedAt: l.at}
		if l.state != "deployed" && l.state != "superseded" {
			c.State, c.Problem = "failed", "Helm la note « "+l.state+" »."
			if strings.HasPrefix(l.state, "pending") {
				c.State, c.Problem = "working", ""
			}
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b core.KubeChart) int {
		return cmp.Or(cmp.Compare(a.Space, b.Space), cmp.Compare(a.Name, b.Name))
	})
	return out, helm, nil
}

// chartState suit la tâche qui installe. En cas d'échec, ses derniers mots
// disent pourquoi.
func (s *session) chartState(ctx context.Context, x unstructured.Unstructured) (string, string) {
	name, _, _ := unstructured.NestedString(x.Object, "status", "jobName")
	if name == "" {
		return "working", ""
	}
	job, err := s.api.BatchV1().Jobs(x.GetNamespace()).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "working", ""
	}
	// Une demande plus récente que la tâche attend encore la sienne.
	for _, f := range x.GetManagedFields() {
		if f.Manager == manager && f.Time != nil && f.Time.After(job.CreationTimestamp.Time) {
			return "working", ""
		}
	}
	if job.Status.Succeeded > 0 && x.GetDeletionTimestamp() == nil {
		return "ready", ""
	}
	pods, err := s.api.CoreV1().Pods(job.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + name})
	if err != nil {
		return "working", ""
	}
	slices.SortFunc(pods.Items, func(a, b corev1.Pod) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
	const failed = "L'opération a échoué, Kubernetes réessaie."
	for _, p := range pods.Items {
		for _, c := range p.Status.ContainerStatuses {
			if w := c.State.Waiting; w != nil && (w.Reason == "ErrImagePull" || w.Reason == "ImagePullBackOff") {
				return "failed", "L'image qui installe les applications Helm n'a pas pu être téléchargée."
			}
			// Un conteneur relancé garde ses derniers mots sous « previous ».
			now, last := c.State.Terminated, c.LastTerminationState.Terminated
			if (now == nil || now.ExitCode == 0) && (last == nil || last.ExitCode == 0) {
				continue
			}
			tail := int64(40)
			raw, err := s.api.CoreV1().Pods(p.Namespace).GetLogs(p.Name, &corev1.PodLogOptions{Container: c.Name, TailLines: &tail, Previous: now == nil}).DoRaw(ctx)
			if err == nil {
				return "failed", cmp.Or(helmSaid(string(raw)), failed)
			}
			return "failed", failed
		}
	}
	if job.Status.Failed > 0 {
		return "failed", failed
	}
	return "working", ""
}

// helmSaid garde la dernière erreur de Helm, sans les traces du script.
func helmSaid(logs string) string {
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if at := strings.Index(lines[i], "Error: "); at >= 0 {
			said := strings.TrimSpace(lines[i][at+len("Error: "):])
			if len(said) > 600 {
				said = strings.ToValidUTF8(said[:600], "") + "…"
			}
			return said
		}
	}
	return ""
}

func (s *session) saveChart(ctx context.Context, o core.ChartOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	if system(o.Space) {
		return core.Refusal("Cet espace de noms est réservé au cluster. Choisissez-en un autre.")
	}
	api := s.chart()
	x, err := api.Get(ctx, o.Name, metav1.GetOptions{})
	exists := err == nil
	switch {
	case apierrors.IsNotFound(err) && o.Update:
		return core.ErrNotFound
	case err != nil && !apierrors.IsNotFound(err):
		return err
	case exists && !o.Update:
		return core.Refusal("Une application Helm porte déjà le nom " + o.Name + ".")
	case !exists:
		x = &unstructured.Unstructured{Object: object{"apiVersion": helmGroup + "/v1", "kind": "HelmChart",
			"metadata": object{"name": o.Name, "labels": object{markOwner: manager}}, "spec": object{}}}
	}
	spec, _ := x.Object["spec"].(object)
	if spec == nil {
		spec = object{}
		x.Object["spec"] = spec
	}
	if exists {
		if at, _ := spec["targetNamespace"].(string); at != "" && at != o.Space {
			return core.Refusal("Helm ne sait pas déplacer une application d'un espace de noms à un autre.")
		}
	}
	had, _ := spec["valuesContent"].(string)
	values, err := unveilText(o.Values, had)
	if err != nil {
		return err
	}
	var tree any
	if err := yaml.Unmarshal([]byte(values), &tree); err != nil {
		return core.Refusal("Les réglages ne sont pas du YAML lisible : " + err.Error())
	}
	if _, ok := tree.(object); !ok && tree != nil {
		return core.Refusal("Les réglages doivent être une suite de « nom: valeur ».")
	}
	for k, v := range map[string]string{"chart": o.Chart, "repo": o.Repo, "version": o.Version, "valuesContent": values} {
		if v == "" {
			delete(spec, k)
		} else {
			spec[k] = v
		}
	}
	spec["targetNamespace"], spec["createNamespace"] = o.Space, true
	// Écrire côté serveur échoue dès qu'un réglage a été changé ailleurs, par
	// Nexora ou par la montée en charge automatique.
	spec["serverSide"] = "false"
	// Par défaut, un échec désinstalle puis réinstalle : des données y resteraient.
	// Les K3s plus anciens ne savent pas réessayer sur place, et s'arrêtent là.
	for _, policy := range []string{"retry", "abort"} {
		spec["failurePolicy"] = policy
		if exists {
			_, err = api.Update(ctx, x, update)
		} else {
			_, err = api.Create(ctx, x, create)
		}
		if !apierrors.IsInvalid(err) {
			break
		}
	}
	return err
}

func (s *session) chartValues(ctx context.Context, name string) (*core.KubePaper, error) {
	x, err := s.chart().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	text, _, _ := unstructured.NestedString(x.Object, "spec", "valuesContent")
	h := hider{}
	return &core.KubePaper{Text: h.text("réglages", text), Hidden: len(h)}, nil
}

// --- Entrées HTTP ---

func entryOf(x netv1.Ingress) core.KubeEntry {
	out := core.KubeEntry{Space: x.Namespace, Name: x.Name, Paths: []core.EntryPath{}}
	if x.Spec.IngressClassName != nil {
		out.Front = *x.Spec.IngressClassName
	}
	for k := range x.Annotations {
		out.Custom = out.Custom || k != lastWrite
	}
	out.Custom = out.Custom || len(x.Spec.Rules) != 1 || len(x.Spec.TLS) > 1 || x.Spec.DefaultBackend != nil
	if len(x.Spec.TLS) > 0 {
		out.Cert = x.Spec.TLS[0].SecretName
	}
	for _, r := range x.Spec.Rules {
		out.Host = cmp.Or(out.Host, r.Host)
		if r.HTTP == nil {
			continue
		}
		for _, p := range r.HTTP.Paths {
			out.Custom = out.Custom || p.PathType == nil || *p.PathType != netv1.PathTypePrefix
			e := core.EntryPath{Path: cmp.Or(p.Path, "/")}
			if b := p.Backend.Service; b != nil {
				e.Service, e.Port = b.Name, int(b.Port.Number)
				out.Custom = out.Custom || b.Port.Name != ""
			} else {
				out.Custom = true
			}
			out.Paths = append(out.Paths, e)
		}
	}
	return out
}

func (s *session) saveEntry(ctx context.Context, o core.EntryOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	list, err := s.api.NetworkingV1().Ingresses(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	var was *netv1.Ingress
	for i, x := range list.Items {
		if o.Name != "" && x.Namespace == o.Space && x.Name == o.Name {
			was = &list.Items[i]
			continue
		}
		for _, r := range x.Spec.Rules {
			if r.Host == o.Host && r.HTTP != nil && slices.ContainsFunc(r.HTTP.Paths, func(p netv1.HTTPIngressPath) bool {
				return slices.ContainsFunc(o.Paths, func(q core.EntryPath) bool { return q.Path == cmp.Or(p.Path, "/") })
			}) {
				return core.Refusal("L'entrée " + place(x.Namespace, x.Name) + " répond déjà à " + o.Host + ".")
			}
		}
	}
	if o.Name != "" && was == nil {
		return core.ErrNotFound
	}
	if was != nil && entryOf(*was).Custom {
		return core.Refusal("Cette entrée a des réglages que Nexora n'affiche pas. Modifiez sa définition dans « Objets ».")
	}
	kind, paths := netv1.PathTypePrefix, []netv1.HTTPIngressPath{}
	for _, p := range o.Paths {
		front, err := s.api.CoreV1().Services(o.Space).Get(ctx, p.Service, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return core.Refusal("L'adresse " + p.Service + " n'existe pas dans l'espace " + o.Space + ".")
		}
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(front.Spec.Ports, func(x corev1.ServicePort) bool { return int(x.Port) == p.Port }) {
			return core.Refusal(fmt.Sprintf("%s ne répond pas sur le port %d.", p.Service, p.Port))
		}
		paths = append(paths, netv1.HTTPIngressPath{Path: p.Path, PathType: &kind, Backend: netv1.IngressBackend{
			Service: &netv1.IngressServiceBackend{Name: p.Service, Port: netv1.ServiceBackendPort{Number: int32(p.Port)}}}})
	}
	x := was
	if x == nil {
		x = &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: core.KubeSlug(strings.ReplaceAll(o.Host, "*", "tous")), Namespace: o.Space, Labels: owned(nil)}}
	}
	x.Spec = netv1.IngressSpec{Rules: []netv1.IngressRule{{Host: o.Host, IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: paths}}}}}
	if o.Front != "" {
		x.Spec.IngressClassName = &o.Front
	}
	if o.Cert != "" {
		x.Spec.TLS = []netv1.IngressTLS{{Hosts: []string{o.Host}, SecretName: o.Cert}}
	}
	api := s.api.NetworkingV1().Ingresses(o.Space)
	if was != nil {
		_, err = api.Update(ctx, x, update)
		return err
	}
	_, err = api.Create(ctx, x, create)
	return err
}

// --- Plafonds d'un espace de noms ---

func amount(q resource.Quantity) float64 { return q.AsApproximateFloat64() }

func quotaOf(q corev1.ResourceQuota, ranges []corev1.LimitRange) (*core.KubeQuota, []core.KubeUsage) {
	out, uses := &core.KubeQuota{Space: q.Namespace}, []core.KubeUsage{}
	for _, m := range []struct {
		what string
		name corev1.ResourceName
	}{{"cpu", corev1.ResourceLimitsCPU}, {"memory", corev1.ResourceLimitsMemory}, {"pods", corev1.ResourcePods}, {"storage", corev1.ResourceRequestsStorage}} {
		hard, ok := q.Spec.Hard[m.name]
		if !ok {
			continue
		}
		uses = append(uses, core.KubeUsage{What: m.what, Used: amount(q.Status.Used[m.name]), Limit: amount(hard)})
		switch m.what {
		case "cpu":
			out.CPUs = amount(hard)
		case "memory":
			out.MemoryBytes = hard.Value()
		case "pods":
			out.Pods = int(hard.Value())
		case "storage":
			out.StorageBytes = hard.Value()
		}
	}
	for _, r := range ranges {
		if r.Namespace == q.Namespace && r.Name == ruleName {
			for _, i := range r.Spec.Limits {
				if i.Type == corev1.LimitTypeContainer {
					out.EachCPUs, out.EachMemory = amount(i.Default[corev1.ResourceCPU]), i.Default.Memory().Value()
				}
			}
		}
	}
	return out, uses
}

func cpus(n float64) resource.Quantity {
	return *resource.NewMilliQuantity(int64(n*1000+.5), resource.DecimalSI)
}
func size(n int64) resource.Quantity { return *resource.NewQuantity(n, resource.BinarySI) }

func (s *session) saveQuota(ctx context.Context, o core.KubeQuota) error {
	if err := o.Check(); err != nil {
		return err
	}
	if system(o.Space) {
		return core.Refusal("Plafonner les composants du cluster arrêterait vos services Kubernetes.")
	}
	hard, each := corev1.ResourceList{}, corev1.ResourceList{}
	if o.CPUs > 0 {
		hard[corev1.ResourceLimitsCPU], each[corev1.ResourceCPU] = cpus(o.CPUs), cpus(o.EachCPUs)
	}
	if o.MemoryBytes > 0 {
		hard[corev1.ResourceLimitsMemory], each[corev1.ResourceMemory] = size(o.MemoryBytes), size(o.EachMemory)
	}
	if o.Pods > 0 {
		hard[corev1.ResourcePods] = *resource.NewQuantity(int64(o.Pods), resource.DecimalSI)
	}
	if o.StorageBytes > 0 {
		hard[corev1.ResourceRequestsStorage] = size(o.StorageBytes)
	}
	c, meta := s.api.CoreV1(), metav1.ObjectMeta{Name: ruleName, Namespace: o.Space, Labels: owned(nil)}
	// La part par défaut d'abord : un plafond seul bloquerait les pods sans limite.
	if len(each) > 0 {
		// Réserver peu : un conteneur au repos ne retient pas la part d'un autre.
		low := corev1.ResourceList{}
		if o.CPUs > 0 {
			low[corev1.ResourceCPU] = cpus(o.EachCPUs / 10)
		}
		x := &corev1.LimitRange{ObjectMeta: meta, Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{Type: corev1.LimitTypeContainer, Default: each, DefaultRequest: low}}}}
		_, err := c.LimitRanges(o.Space).Create(ctx, x, create)
		if apierrors.IsAlreadyExists(err) {
			_, err = c.LimitRanges(o.Space).Update(ctx, x, update)
		}
		if err != nil {
			return err
		}
	} else if err := c.LimitRanges(o.Space).Delete(ctx, ruleName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	x := &corev1.ResourceQuota{ObjectMeta: meta, Spec: corev1.ResourceQuotaSpec{Hard: hard}}
	_, err := c.ResourceQuotas(o.Space).Create(ctx, x, create)
	if apierrors.IsAlreadyExists(err) {
		_, err = c.ResourceQuotas(o.Space).Update(ctx, x, update)
	}
	return err
}

func (s *session) dropQuota(ctx context.Context, ns string) error {
	c := s.api.CoreV1()
	if err := c.ResourceQuotas(ns).Delete(ctx, ruleName, metav1.DeleteOptions{}); err != nil {
		return err
	}
	if err := c.LimitRanges(ns).Delete(ctx, ruleName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// --- Accès limités ---

func (s *session) saveAccount(ctx context.Context, o core.AccountOrder) (*core.KubePass, error) {
	ns, name := cmp.Or(o.Space, metav1.NamespaceSystem), accountPart+o.Name
	if o.Space != "" && system(o.Space) {
		return nil, core.Refusal("Cet espace de noms est réservé au cluster.")
	}
	api := s.api.CoreV1().ServiceAccounts(ns)
	a, err := api.Get(ctx, name, metav1.GetOptions{})
	switch {
	case err == nil && !o.Renew:
		return nil, core.Refusal("Un accès porte déjà ce nom.")
	case err == nil:
		o.Right = a.Annotations[markRight]
	case !apierrors.IsNotFound(err) || o.Renew:
		return nil, err
	default:
		no := false
		a = &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: owned(map[string]string{markAccount: o.Name}), Annotations: map[string]string{markRight: o.Right}}, AutomountServiceAccountToken: &no}
		if a, err = api.Create(ctx, a, create); err != nil {
			return nil, err
		}
		meta := metav1.ObjectMeta{Name: name, Labels: owned(nil)}
		who := []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: ns}}
		role := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: o.Right}
		if o.Space == "" {
			_, err = s.api.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: meta, Subjects: who, RoleRef: role}, create)
		} else {
			_, err = s.api.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: meta, Subjects: who, RoleRef: role}, create)
		}
		if err != nil {
			_ = api.Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{})
			return nil, err
		}
	}
	life := int64(o.Days) * 86400
	t, err := api.CreateToken(ctx, name, &authv1.TokenRequest{Spec: authv1.TokenRequestSpec{ExpirationSeconds: &life}}, create)
	if err != nil {
		if !o.Renew {
			_ = s.dropAccount(context.WithoutCancel(ctx), o.Space, o.Name)
		}
		return nil, err
	}
	until := t.Status.ExpirationTimestamp.Time
	if a.Annotations == nil {
		a.Annotations = map[string]string{}
	}
	a.Annotations[markUntil] = until.Format(time.RFC3339)
	if _, err := api.Update(ctx, a, update); err != nil {
		return nil, err
	}
	text, tunnel, err := s.pass(o, t.Status.Token)
	return &core.KubePass{Text: text, Until: until, Tunnel: tunnel}, err
}

// pass écrit le fichier que kubectl attend. L'API de K3s reste fermée à
// Internet : on la joint par une passerelle SSH, comme les accès locaux.
func (s *session) pass(o core.AccountOrder, token string) (string, bool, error) {
	server, name := s.conf.Host, s.conf.TLSClientConfig.ServerName
	host, port, err := net.SplitHostPort(strings.TrimPrefix(server, "https://"))
	if err != nil {
		return "", false, err
	}
	if s.near {
		server = "https://127.0.0.1:" + port
	}
	cluster := object{"server": server, "certificate-authority-data": s.conf.TLSClientConfig.CAData}
	if s.near || name != host {
		cluster["tls-server-name"] = name
	}
	place := object{"cluster": "nexora", "user": o.Name}
	if o.Space != "" {
		place["namespace"] = o.Space
	}
	raw, err := json.Marshal(object{"apiVersion": "v1", "kind": "Config", "current-context": "nexora",
		"clusters": []any{object{"name": "nexora", "cluster": cluster}},
		"users":    []any{object{"name": o.Name, "user": object{"token": token}}},
		"contexts": []any{object{"name": "nexora", "context": place}}})
	if err != nil {
		return "", false, err
	}
	text, err := yaml.JSONToYAML(raw)
	return string(text), s.near, err
}

// dropAccount coupe tout de suite les accès donnés : leur compte n'existe plus.
func (s *session) dropAccount(ctx context.Context, space, account string) error {
	ns, name := cmp.Or(space, metav1.NamespaceSystem), accountPart+account
	a, err := s.api.CoreV1().ServiceAccounts(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if a.Labels[markAccount] != account {
		return core.Refusal("Ce compte n'a pas été créé par Nexora.")
	}
	if err := s.api.CoreV1().ServiceAccounts(ns).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return err
	}
	if space == "" {
		err = s.api.RbacV1().ClusterRoleBindings().Delete(ctx, name, metav1.DeleteOptions{})
	} else {
		err = s.api.RbacV1().RoleBindings(ns).Delete(ctx, name, metav1.DeleteOptions{})
	}
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
