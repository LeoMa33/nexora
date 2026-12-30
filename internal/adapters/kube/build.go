package kube

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/registry"
)

const (
	labelName     = "app.kubernetes.io/name"
	labelInstance = "app.kubernetes.io/instance"
	stateful      = "stateful"
	volumeSize    = 1 << 30
)

var update = metav1.UpdateOptions{FieldManager: manager}
var create = metav1.CreateOptions{FieldManager: manager}

// app est un service avec sa description complète, prête à être renvoyée.
type app struct {
	meta     *metav1.ObjectMeta
	template *corev1.PodTemplateSpec
	replicas **int32
	strategy *appsv1.DeploymentStrategy
	save     func(ctx context.Context) error
}

func (s *session) open(ctx context.Context, l load) (app, error) {
	apps, get := s.api.AppsV1(), metav1.GetOptions{}
	switch l.kind {
	case "Deployment":
		d, err := apps.Deployments(l.ns).Get(ctx, l.name, get)
		if err != nil {
			return app{}, err
		}
		return app{&d.ObjectMeta, &d.Spec.Template, &d.Spec.Replicas, &d.Spec.Strategy, func(ctx context.Context) error {
			_, err := apps.Deployments(l.ns).Update(ctx, d, update)
			return err
		}}, nil
	case "StatefulSet":
		d, err := apps.StatefulSets(l.ns).Get(ctx, l.name, get)
		if err != nil {
			return app{}, err
		}
		return app{&d.ObjectMeta, &d.Spec.Template, &d.Spec.Replicas, nil, func(ctx context.Context) error {
			_, err := apps.StatefulSets(l.ns).Update(ctx, d, update)
			return err
		}}, nil
	case "DaemonSet":
		d, err := apps.DaemonSets(l.ns).Get(ctx, l.name, get)
		if err != nil {
			return app{}, err
		}
		return app{&d.ObjectMeta, &d.Spec.Template, nil, nil, func(ctx context.Context) error {
			_, err := apps.DaemonSets(l.ns).Update(ctx, d, update)
			return err
		}}, nil
	}
	return app{}, core.Refusal("Kubernetes ne sait pas modifier un pod seul ou une tâche une fois lancés.")
}

// Draft lit les réglages d'un service, sans ses valeurs sensibles.
func (r *Reader) Draft(ctx context.Context, id string) (core.Draft, error) {
	s, l, err := r.find(id)
	if err != nil {
		return core.Draft{}, err
	}
	a, err := s.open(ctx, l)
	if err != nil {
		return core.Draft{}, refusalOf(err)
	}
	front, err := s.front(ctx, l)
	if err != nil {
		return core.Draft{}, refusalOf(err)
	}
	return draftOf(l, a, front), nil
}

func draftOf(l load, a app, front *corev1.Service) core.Draft {
	c := pick(a.template)
	d := core.Draft{
		Orchestrator: core.KindKubernetes, Name: l.name, Stack: stackOf(l.ns), Mode: l.mode, Replicas: 1,
		Command: []string{}, Env: []core.EnvVar{}, Ports: []core.DraftPort{}, Mounts: []core.Mount{}, Networks: []string{},
		Secrets: []core.DraftFile{}, Configs: []core.DraftFile{}, Version: uint64(a.meta.Generation),
		StartFirst: a.strategy != nil && a.strategy.Type != appsv1.RecreateDeploymentStrategyType,
	}
	d.Image, _, _ = strings.Cut(c.Image, "@")
	if a.replicas != nil && *a.replicas != nil {
		d.Replicas = int(**a.replicas)
	}
	if d.CommandHidden = core.HidesSecret(c.Args); !d.CommandHidden && c.Args != nil {
		d.Command = c.Args
	}
	for _, e := range c.Env {
		if from := origin(e); from != "" {
			d.Env = append(d.Env, core.EnvVar{Name: e.Name, Hidden: true, From: from})
		} else {
			d.Env = append(d.Env, core.ParseEnv(e.Name+"="+e.Value))
		}
	}
	d.Limits, d.Fine = limitsOf(c), fineOf(a.template)
	for _, m := range c.VolumeMounts {
		x, secret, config := describe(a.template, m)
		switch {
		case secret != nil:
			d.Secrets = append(d.Secrets, *secret)
		case config != nil:
			d.Configs = append(d.Configs, *config)
		default:
			d.Mounts = append(d.Mounts, x)
		}
	}
	if front != nil {
		mode := reach(front.Spec.Type)
		for _, p := range front.Spec.Ports {
			d.Ports = append(d.Ports, core.DraftPort{Target: targetOf(l, p), Published: shown(mode, p), Protocol: strings.ToLower(string(cmp.Or(p.Protocol, corev1.ProtocolTCP))), Mode: mode})
		}
	}
	return d
}

func reach(t corev1.ServiceType) string {
	switch t {
	case corev1.ServiceTypeNodePort:
		return "node"
	case corev1.ServiceTypeLoadBalancer:
		return "balancer"
	}
	return "cluster"
}

func shown(mode string, p corev1.ServicePort) int {
	if mode == "node" {
		return int(p.NodePort)
	}
	return int(p.Port)
}

func origin(e corev1.EnvVar) string {
	switch v := e.ValueFrom; {
	case v == nil:
		return ""
	case v.SecretKeyRef != nil:
		return "secret:" + v.SecretKeyRef.Name + "/" + v.SecretKeyRef.Key
	case v.ConfigMapKeyRef != nil:
		return "config:" + v.ConfigMapKeyRef.Name + "/" + v.ConfigMapKeyRef.Key
	case v.FieldRef != nil:
		return "champ:" + v.FieldRef.FieldPath
	}
	return "autre:"
}

func limitsOf(c *corev1.Container) core.Limits { return amounts(c.Resources.Limits) }

// pick rend le conteneur que Nexora montre et modifie.
func pick(t *corev1.PodTemplateSpec) *corev1.Container {
	name := mainContainer(*t).Name
	for i := range t.Spec.Containers {
		if t.Spec.Containers[i].Name == name {
			return &t.Spec.Containers[i]
		}
	}
	t.Spec.Containers = []corev1.Container{{}}
	return &t.Spec.Containers[0]
}

// describe traduit un montage. Un seul des trois résultats a un sens.
func describe(t *corev1.PodTemplateSpec, m corev1.VolumeMount) (core.Mount, *core.DraftFile, *core.DraftFile) {
	out := core.Mount{Type: "volume", Source: m.Name, Target: m.MountPath, ReadOnly: m.ReadOnly}
	for _, v := range t.Spec.Volumes {
		if v.Name != m.Name {
			continue
		}
		switch {
		case v.Secret != nil:
			return out, &core.DraftFile{Name: v.Secret.SecretName, Key: m.SubPath, Path: m.MountPath}, nil
		case v.ConfigMap != nil:
			return out, nil, &core.DraftFile{Name: v.ConfigMap.Name, Key: m.SubPath, Path: m.MountPath}
		case v.PersistentVolumeClaim != nil:
			out.Source = v.PersistentVolumeClaim.ClaimName
		case v.HostPath != nil:
			out.Type, out.Source = "bind", v.HostPath.Path
		case v.EmptyDir != nil:
			out.Type, out.Source = "tmpfs", ""
		}
	}
	return out, nil, nil
}

// front rend l'adresse principale d'un service : celle qui porte son nom,
// sinon la première qui mène à lui.
func (s *session) front(ctx context.Context, l load) (*corev1.Service, error) {
	list, err := s.api.CoreV1().Services(l.ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var found *corev1.Service
	for i := range list.Items {
		x := &list.Items[i]
		if !picks(*x, l.template.Labels) || x.Spec.ClusterIP == corev1.ClusterIPNone || x.Spec.Type == corev1.ServiceTypeExternalName {
			continue
		}
		if x.Name == l.name {
			return x, nil
		}
		if found == nil {
			found = x
		}
	}
	return found, nil
}

// undo retire ce qu'une opération refusée avait créé.
type undo []func(context.Context) error

func (u undo) run(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range slices.Backward(u) {
		_ = f(ctx)
	}
}

func (r *Reader) current() (*session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link == nil {
		return nil, core.Refusal("Aucun cluster Kubernetes n'est relié à Nexora.")
	}
	return r.link, nil
}

func owned(extra map[string]string) map[string]string {
	out := map[string]string{markOwner: manager}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// CreateService crée le service, et avant lui ce dont il a besoin. Si
// Kubernetes refuse le service, ce qui vient d'être créé est retiré.
func (r *Reader) CreateService(ctx context.Context, o core.DraftOrder) (core.Created, error) {
	d := o.Draft
	if err := d.Check(); err != nil {
		return core.Created{}, err
	}
	if d.Mode != "replicated" && d.Mode != "global" {
		return core.Created{}, core.Refusal("Nexora ne crée pas encore de tâche unique.")
	}
	s, err := r.current()
	if err != nil {
		return core.Created{}, err
	}
	defer s.soon()
	made := undo{}
	id, err := s.build(ctx, d, o.Auth, nil, &made)
	if err != nil {
		made.run(ctx)
		return core.Created{}, refusalOf(err)
	}
	return core.Created{ID: id}, nil
}

// build crée un service. shape complète sa description avant l'envoi.
func (s *session) build(ctx context.Context, d core.Draft, auth *core.RegistryAuth, shape func(*metav1.ObjectMeta, *corev1.PodTemplateSpec), made *undo) (string, error) {
	ns := cmp.Or(d.Stack, metav1.NamespaceDefault)
	if err := s.space(ctx, ns, made); err != nil {
		return "", err
	}
	if err := s.vacant(ctx, ns, d.Name); err != nil {
		return "", err
	}
	tags := map[string]string{labelName: d.Name, labelInstance: d.Name}
	no := false
	meta := metav1.ObjectMeta{Name: d.Name, Namespace: ns, Labels: owned(tags)}
	t := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: owned(tags)}, Spec: corev1.PodSpec{
		// Un service n'a pas à parler à l'API de Kubernetes.
		AutomountServiceAccountToken: &no, EnableServiceLinks: &no,
		Containers: []corev1.Container{{Name: d.Name}},
	}}
	if err := s.fill(ctx, ns, &t, d, auth, made); err != nil {
		return "", err
	}
	if i := slices.IndexFunc(d.Ports, func(p core.DraftPort) bool { return p.Protocol == "tcp" }); i >= 0 && d.Fine.Health.Kind != core.ProbeNone && t.Spec.Containers[0].ReadinessProbe == nil {
		// Le trafic n'arrive qu'une fois le port ouvert : une mise à jour ne coupe pas.
		t.Spec.Containers[0].ReadinessProbe = &corev1.Probe{PeriodSeconds: 5, ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(int32(d.Ports[i].Target))}}}
	}
	if shape != nil {
		shape(&meta, &t)
	}
	l := load{ns: ns, name: d.Name, template: t}
	if err := s.reopen(ctx, l, nil, d.Ports, tags, made); err != nil {
		return "", err
	}
	sel := &metav1.LabelSelector{MatchLabels: tags}
	apps := s.api.AppsV1()
	if d.Mode == "global" {
		x, err := apps.DaemonSets(ns).Create(ctx, &appsv1.DaemonSet{ObjectMeta: meta, Spec: appsv1.DaemonSetSpec{Selector: sel, Template: t}}, create)
		if err != nil {
			return "", err
		}
		*made = append(*made, func(ctx context.Context) error {
			return apps.DaemonSets(ns).Delete(ctx, d.Name, metav1.DeleteOptions{})
		})
		return idOf(x.UID), nil
	}
	n := int32(d.Replicas)
	x, err := apps.Deployments(ns).Create(ctx, &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{
		Replicas: &n, Selector: sel, Template: t, Strategy: strategy(d.StartFirst),
	}}, create)
	if err != nil {
		return "", err
	}
	*made = append(*made, func(ctx context.Context) error {
		return apps.Deployments(ns).Delete(ctx, d.Name, metav1.DeleteOptions{})
	})
	return idOf(x.UID), nil
}

func strategy(startFirst bool) appsv1.DeploymentStrategy {
	if !startFirst {
		return appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}
	none, one := intstr.FromInt32(0), intstr.FromInt32(1)
	return appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &none, MaxSurge: &one}}
}

func (s *session) space(ctx context.Context, ns string, made *undo) error {
	api := s.api.CoreV1().Namespaces()
	x, err := api.Get(ctx, ns, metav1.GetOptions{})
	if err == nil {
		if x.DeletionTimestamp != nil {
			return core.Refusal("L'espace de noms " + ns + " est en cours de suppression.")
		}
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	if _, err = api.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: owned(nil)}}, create); err != nil {
		return err
	}
	*made = append(*made, func(ctx context.Context) error { return api.Delete(ctx, ns, metav1.DeleteOptions{}) })
	return nil
}

// vacant refuse un nom déjà porté, quel que soit le type du service.
func (s *session) vacant(ctx context.Context, ns, name string) error {
	apps, get := s.api.AppsV1(), metav1.GetOptions{}
	for _, err := range []error{
		func() error { _, err := apps.Deployments(ns).Get(ctx, name, get); return err }(),
		func() error { _, err := apps.StatefulSets(ns).Get(ctx, name, get); return err }(),
		func() error { _, err := apps.DaemonSets(ns).Get(ctx, name, get); return err }(),
	} {
		if err == nil {
			return core.Refusal("Un service Kubernetes porte déjà le nom " + place(ns, name) + ".")
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// UpdateService applique les réglages d'un service et laisse intacts ceux que
// Nexora n'affiche pas.
func (r *Reader) UpdateService(ctx context.Context, id string, o core.DraftOrder) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	d := o.Draft
	if d.Orchestrator != core.KindKubernetes || d.Name != l.name || d.Stack != stackOf(l.ns) {
		return core.Refusal("Kubernetes ne sait ni renommer un service, ni le changer d'espace de noms.")
	}
	if err := checkUpdate(d, l); err != nil {
		return err
	}
	a, err := s.open(ctx, l)
	if err != nil {
		return refusalOf(err)
	}
	if uint64(a.meta.Generation) != d.Version {
		return core.Refusal("Ce service a changé depuis l'ouverture de cette page. Rechargez-la pour partir de ses réglages actuels.")
	}
	front, err := s.front(ctx, l)
	if err != nil {
		return refusalOf(err)
	}
	defer s.soon()
	made := undo{}
	if err := s.fill(ctx, l.ns, a.template, d, o.Auth, &made); err != nil {
		made.run(ctx)
		return refusalOf(err)
	}
	h, err := s.scalerFor(ctx, l)
	if err != nil {
		return refusalOf(err)
	}
	// Le nombre de répliques a pu changer depuis l'ouverture de la page : quand
	// Kubernetes le règle seul, seuls l'arrêt et le redémarrage le touchent.
	auto := h != nil && d.Replicas > 0 && a.replicas != nil && *a.replicas != nil && **a.replicas > 0
	if a.replicas != nil && !auto {
		n := int32(d.Replicas)
		*a.replicas = &n
		if n > 0 {
			delete(a.meta.Annotations, markReplicas)
		}
	}
	if a.strategy != nil {
		if was := a.strategy.Type != appsv1.RecreateDeploymentStrategyType; was != d.StartFirst {
			*a.strategy = strategy(d.StartFirst)
		}
	}
	if err := a.save(ctx); err != nil {
		made.run(ctx)
		return refusalOf(err)
	}
	pick := l.template.Labels
	if sel, err := metav1.ParseToLabelSelector(l.selector); err == nil && len(sel.MatchLabels) > 0 {
		pick = sel.MatchLabels
	}
	if err := s.reopen(ctx, l, front, d.Ports, pick, &undo{}); err != nil {
		return core.Refusal("Les réglages sont enregistrés, mais pas les ports. " + refusalOf(err).Error())
	}
	return nil
}

// checkUpdate accepte les noms qu'un autre outil a choisis : seuls les
// changements suivent les règles de Nexora.
func checkUpdate(d core.Draft, l load) error {
	if err := d.Check(); err != nil {
		return err
	}
	if l.kind == "StatefulSet" {
		fixed := []core.Mount{}
		for _, m := range pick(&l.template).VolumeMounts {
			if x, secret, config := describe(&l.template, m); secret == nil && config == nil {
				fixed = append(fixed, x)
			}
		}
		if !slices.Equal(fixed, d.Mounts) {
			return core.Refusal("Chaque réplique de ce service a son propre volume : Kubernetes n'en change plus la liste après la création.")
		}
	}
	return nil
}

// fill reporte les réglages dans la description du pod.
func (s *session) fill(ctx context.Context, ns string, t *corev1.PodTemplateSpec, d core.Draft, auth *core.RegistryAuth, made *undo) error {
	c := pick(t)
	if image, _, _ := strings.Cut(c.Image, "@"); image != d.Image || d.Refresh {
		c.Image = d.Image
	}
	if d.Refresh {
		c.ImagePullPolicy = corev1.PullAlways
		if t.Annotations == nil {
			t.Annotations = map[string]string{}
		}
		t.Annotations[markRestart] = time.Now().Format(time.RFC3339)
	}
	if !d.CommandHidden && !slices.Equal(c.Args, d.Command) {
		c.Args = d.Command
	}
	env, err := mergeEnv(c.Env, d.Env)
	if err != nil {
		return err
	}
	c.Env = env
	setLimit(c, corev1.ResourceMemory, limitsOf(c).MemoryBytes != d.Limits.MemoryBytes, resource.NewQuantity(d.Limits.MemoryBytes, resource.BinarySI))
	setLimit(c, corev1.ResourceCPU, limitsOf(c).CPUs != d.Limits.CPUs, resource.NewMilliQuantity(int64(d.Limits.CPUs*1000+0.5), resource.DecimalSI))
	fillFine(t, d.Fine)
	if auth != nil {
		name, err := s.pullSecret(ctx, ns, *auth)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(t.Spec.ImagePullSecrets, func(x corev1.LocalObjectReference) bool { return x.Name == name }) {
			t.Spec.ImagePullSecrets = append(t.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
		}
	}
	return s.mount(ctx, ns, t, c, d, made)
}

func setLimit(c *corev1.Container, name corev1.ResourceName, changed bool, v *resource.Quantity) {
	if !changed {
		return
	}
	if v.IsZero() {
		delete(c.Resources.Limits, name)
		return
	}
	if c.Resources.Limits == nil {
		c.Resources.Limits = corev1.ResourceList{}
	}
	c.Resources.Limits[name] = *v
	// Une réservation au-dessus de la limite serait refusée.
	if min, ok := c.Resources.Requests[name]; ok && min.Cmp(*v) > 0 {
		c.Resources.Requests[name] = *v
	}
}

// mergeEnv garde la valeur en place des variables masquées.
func mergeEnv(old []corev1.EnvVar, env []core.EnvVar) ([]corev1.EnvVar, error) {
	kept := map[string]corev1.EnvVar{}
	for _, e := range old {
		kept[e.Name] = e
	}
	out := make([]corev1.EnvVar, 0, len(env))
	for _, e := range env {
		x := corev1.EnvVar{Name: e.Name, Value: e.Value}
		switch {
		case e.Hidden:
			var ok bool
			if x, ok = kept[e.Name]; !ok {
				return nil, core.Refusal("La variable " + e.Name + " n'a plus de valeur. Écrivez-la à nouveau.")
			}
		case e.From != "":
			name, key, _ := strings.Cut(strings.TrimPrefix(e.From, "secret:"), "/")
			x = corev1.EnvVar{Name: e.Name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}}}
		}
		out = append(out, x)
	}
	return out, nil
}

// mount refait la liste des montages. Ceux qui n'ont pas changé gardent toutes
// leurs options.
func (s *session) mount(ctx context.Context, ns string, t *corev1.PodTemplateSpec, c *corev1.Container, d core.Draft, made *undo) error {
	type known struct {
		at     corev1.VolumeMount
		x      core.Mount
		secret *core.DraftFile
		config *core.DraftFile
	}
	old := []known{}
	for _, m := range c.VolumeMounts {
		x, secret, config := describe(t, m)
		old = append(old, known{m, x, secret, config})
	}
	c.VolumeMounts = nil
	add := func(at corev1.VolumeMount, source corev1.VolumeSource) {
		at.Name = volumeFor(t, source)
		c.VolumeMounts = append(c.VolumeMounts, at)
	}
	for _, m := range d.Mounts {
		if i := slices.IndexFunc(old, func(k known) bool {
			return k.secret == nil && k.config == nil && k.x.Type == m.Type && k.x.Source == m.Source && k.x.Target == m.Target
		}); i >= 0 {
			at := old[i].at
			at.ReadOnly = m.ReadOnly
			c.VolumeMounts = append(c.VolumeMounts, at)
			continue
		}
		at := corev1.VolumeMount{MountPath: m.Target, ReadOnly: m.ReadOnly}
		switch m.Type {
		case "volume":
			if err := s.claim(ctx, ns, m, made); err != nil {
				return err
			}
			add(at, corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: m.Source}})
		case "bind":
			add(at, corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: m.Source}})
		case "tmpfs":
			add(at, corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}})
		default:
			return core.Refusal("Kubernetes ne connaît pas ce type de volume : " + m.Type + ".")
		}
	}
	for i, list := range [][]core.DraftFile{d.Secrets, d.Configs} {
		for _, f := range list {
			want := core.DraftFile{Name: f.Name, Key: f.Key, Path: f.Path}
			if n := slices.IndexFunc(old, func(k known) bool {
				x := []*core.DraftFile{k.secret, k.config}[i]
				return x != nil && *x == want
			}); n >= 0 && f.Value == "" {
				c.VolumeMounts = append(c.VolumeMounts, old[n].at)
				continue
			}
			if f.Value != "" {
				if want.Key == "" {
					want.Key = path.Base(f.Path)
				}
				if err := s.file(ctx, ns, i == 0, f.Name, want.Key, []byte(f.Value), made); err != nil {
					return err
				}
			} else if err := s.exists(ctx, ns, i == 0, want); err != nil {
				return err
			}
			source := corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: f.Name}}}
			if i == 0 {
				source = corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: f.Name}}
			}
			add(corev1.VolumeMount{MountPath: f.Path, SubPath: want.Key, ReadOnly: true}, source)
		}
	}
	// Un volume que plus aucun conteneur ne monte n'a pas à rester.
	used := map[string]bool{}
	for _, list := range [][]corev1.Container{t.Spec.InitContainers, t.Spec.Containers} {
		for _, x := range list {
			for _, m := range x.VolumeMounts {
				used[m.Name] = true
			}
		}
	}
	for _, k := range old {
		if !used[k.at.Name] {
			t.Spec.Volumes = slices.DeleteFunc(t.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == k.at.Name })
		}
	}
	return nil
}

var unnamed = regexp.MustCompile(`[^a-z0-9-]+`)

// volumeFor rend le nom, dans le pod, du volume qui vient de cette source.
func volumeFor(t *corev1.PodTemplateSpec, source corev1.VolumeSource) string {
	base := "donnees"
	same := func(v corev1.Volume) bool { return false }
	switch {
	case source.PersistentVolumeClaim != nil:
		base = source.PersistentVolumeClaim.ClaimName
		same = func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == base
		}
	case source.Secret != nil:
		name := source.Secret.SecretName
		base, same = "secret-"+name, func(v corev1.Volume) bool {
			return v.Secret != nil && v.Secret.SecretName == name && v.Secret.Items == nil
		}
	case source.ConfigMap != nil:
		name := source.ConfigMap.Name
		base, same = "fichier-"+name, func(v corev1.Volume) bool {
			return v.ConfigMap != nil && v.ConfigMap.Name == name && v.ConfigMap.Items == nil
		}
	}
	if i := slices.IndexFunc(t.Spec.Volumes, same); i >= 0 {
		return t.Spec.Volumes[i].Name
	}
	base = strings.Trim(unnamed.ReplaceAllString(base, "-"), "-")
	base = strings.TrimRight(base[:min(len(base), 55)], "-")
	name := base
	for i := 2; slices.ContainsFunc(t.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == name }); i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	t.Spec.Volumes = append(t.Spec.Volumes, corev1.Volume{Name: name, VolumeSource: source})
	return name
}

// claim crée le volume s'il n'existe pas encore.
func (s *session) claim(ctx context.Context, ns string, m core.Mount, made *undo) error {
	api := s.api.CoreV1().PersistentVolumeClaims(ns)
	if _, err := api.Get(ctx, m.Source, metav1.GetOptions{}); err == nil || !apierrors.IsNotFound(err) {
		return err
	}
	_, err := api.Create(ctx, &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: m.Source, Namespace: ns, Labels: owned(nil)},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *resource.NewQuantity(max(m.Size, volumeSize), resource.BinarySI)}},
		},
	}, create)
	if err != nil {
		return err
	}
	*made = append(*made, func(ctx context.Context) error { return api.Delete(ctx, m.Source, metav1.DeleteOptions{}) })
	return nil
}

func (s *session) file(ctx context.Context, ns string, secret bool, name, key string, value []byte, made *undo) error {
	meta := metav1.ObjectMeta{Name: name, Namespace: ns, Labels: owned(nil)}
	core1 := s.api.CoreV1()
	var err error
	if secret {
		_, err = core1.Secrets(ns).Create(ctx, &corev1.Secret{ObjectMeta: meta, Data: map[string][]byte{key: value}}, create)
	} else {
		_, err = core1.ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{key: string(value)}}, create)
	}
	if apierrors.IsAlreadyExists(err) {
		return core.Refusal("Le nom " + name + " est déjà pris dans l'espace " + ns + ".")
	}
	if err != nil {
		return err
	}
	*made = append(*made, func(ctx context.Context) error {
		if secret {
			return core1.Secrets(ns).Delete(ctx, name, metav1.DeleteOptions{})
		}
		return core1.ConfigMaps(ns).Delete(ctx, name, metav1.DeleteOptions{})
	})
	return nil
}

// exists refuse un secret ou une entrée absents : le pod attendrait sans fin.
func (s *session) exists(ctx context.Context, ns string, secret bool, f core.DraftFile) error {
	keys := []string{}
	if secret {
		m, err := s.secretMeta(ctx, ns, f.Name)
		if apierrors.IsNotFound(err) {
			return core.Refusal("Le secret " + f.Name + " n'existe pas dans l'espace " + ns + ".")
		}
		if err != nil {
			return err
		}
		keys = keysOf(m.ManagedFields)
	} else {
		m, err := s.api.CoreV1().ConfigMaps(ns).Get(ctx, f.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return core.Refusal("Le fichier " + f.Name + " n'existe pas dans l'espace " + ns + ".")
		}
		if err != nil {
			return err
		}
		keys = sortedKeys(m.Data)
	}
	if f.Key != "" && len(keys) > 0 && !slices.Contains(keys, f.Key) {
		return core.Refusal(f.Name + " n'a pas d'entrée « " + f.Key + " ». Il contient : " + strings.Join(keys, ", ") + ".")
	}
	return nil
}

// reopen règle les ports d'un service. Son adresse interne ne change pas : NPM
// et les autres services s'en servent.
func (s *session) reopen(ctx context.Context, l load, front *corev1.Service, ports []core.DraftPort, sel map[string]string, made *undo) error {
	api := s.api.CoreV1().Services(l.ns)
	if len(ports) == 0 {
		if front == nil || len(front.Spec.Ports) == 0 {
			return nil
		}
		return api.Delete(ctx, front.Name, metav1.DeleteOptions{})
	}
	kind := map[string]corev1.ServiceType{"cluster": corev1.ServiceTypeClusterIP, "node": corev1.ServiceTypeNodePort, "balancer": corev1.ServiceTypeLoadBalancer}[ports[0].Mode]
	list := []corev1.ServicePort{}
	for _, p := range ports {
		x := corev1.ServicePort{Port: int32(p.Target), TargetPort: intstr.FromInt32(int32(p.Target)), Protocol: corev1.Protocol(strings.ToUpper(p.Protocol))}
		if front != nil {
			for _, old := range front.Spec.Ports {
				if targetOf(l, old) == p.Target && cmp.Or(old.Protocol, corev1.ProtocolTCP) == x.Protocol {
					x = old
				}
			}
		}
		switch {
		case p.Mode == "node":
			x.NodePort = int32(p.Published)
		case p.Published > 0:
			x.Port = int32(p.Published)
		}
		if p.Mode == "cluster" {
			x.NodePort = 0
		}
		if x.Name == "" && len(ports) > 1 {
			x.Name = strings.ToLower(string(x.Protocol)) + "-" + strconv.Itoa(int(x.Port))
		}
		list = append(list, x)
	}
	if front != nil {
		if front.Spec.Type == kind && slices.Equal(front.Spec.Ports, list) {
			return nil
		}
		front.Spec.Type, front.Spec.Ports = kind, list
		_, err := api.Update(ctx, front, update)
		return err
	}
	x := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: l.name, Namespace: l.ns, Labels: owned(nil)}, Spec: corev1.ServiceSpec{Type: kind, Selector: sel, Ports: list}}
	if _, err := api.Create(ctx, x, create); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return core.Refusal("L'adresse " + l.name + " est déjà prise dans l'espace " + l.ns + ".")
		}
		return err
	}
	*made = append(*made, func(ctx context.Context) error { return api.Delete(ctx, l.name, metav1.DeleteOptions{}) })
	return nil
}

// pullSecret garde dans l'espace de noms l'accès à un registre privé.
func (s *session) pullSecret(ctx context.Context, ns string, a core.RegistryAuth) (string, error) {
	server := a.Host
	if server == registry.Hub {
		server = "https://index.docker.io/v1/"
	}
	data, err := json.Marshal(map[string]any{"auths": map[string]any{server: map[string]string{
		"username": a.Username, "password": a.Password, "auth": base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Password)),
	}}})
	if err != nil {
		return "", err
	}
	name := "nexora-registre-" + strings.Trim(unnamed.ReplaceAllString(strings.ToLower(a.Host), "-"), "-")
	x := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: owned(nil)}, Type: corev1.SecretTypeDockerConfigJson, Data: map[string][]byte{corev1.DockerConfigJsonKey: data}}
	api := s.api.CoreV1().Secrets(ns)
	if _, err = api.Create(ctx, x, create); apierrors.IsAlreadyExists(err) {
		_, err = api.Update(ctx, x, update)
	}
	return name, err
}

func (r *Reader) CreateVolume(ctx context.Context, o core.VolumeOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	s, err := r.current()
	if err != nil {
		return err
	}
	ns, made := cmp.Or(o.Stack, metav1.NamespaceDefault), undo{}
	if err := s.space(ctx, ns, &made); err != nil {
		return refusalOf(err)
	}
	_, err = s.api.CoreV1().PersistentVolumeClaims(ns).Get(ctx, o.Name, metav1.GetOptions{})
	if err == nil {
		return core.Refusal("Un volume porte déjà ce nom dans l'espace " + ns + ".")
	}
	defer s.soon()
	if err := s.claim(ctx, ns, core.Mount{Source: o.Name, Size: o.Size}, &made); err != nil {
		made.run(ctx)
		return refusalOf(err)
	}
	return nil
}

// DropVolume supprime un volume que plus aucun service ne monte.
func (r *Reader) DropVolume(ctx context.Context, name string) error {
	s, err := r.current()
	if err != nil {
		return err
	}
	ns, claim, _ := strings.Cut(name, "/")
	if system(ns) {
		return core.Refusal("Ce volume appartient au cluster.")
	}
	for end := time.Now().Add(45 * time.Second); ; {
		user, err := s.mounter(ctx, ns, claim)
		if err != nil {
			return refusalOf(err)
		}
		if user == "" {
			break
		}
		if time.Now().After(end) {
			return core.Refusal("Le pod " + user + " l'utilise encore.")
		}
		time.Sleep(time.Second)
	}
	defer s.soon()
	return refusalOf(s.api.CoreV1().PersistentVolumeClaims(ns).Delete(ctx, claim, metav1.DeleteOptions{}))
}

// mounter nomme un pod qui monte ce volume, même en train de s'arrêter.
func (s *session) mounter(ctx context.Context, ns, claim string) (string, error) {
	pods, err := s.api.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	for _, p := range pods.Items {
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claim && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
				return p.Name, nil
			}
		}
	}
	return "", nil
}
