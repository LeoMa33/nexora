package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/npm"
)

const (
	markMove  = "nexora.io/transfert"
	movePart  = "nexora-transfert-"
	moveField = "transfert"
	// Le port public d'un service déplacé vit dans son propre objet : son
	// adresse interne garde ainsi les ports que les autres services appellent.
	publicPart = "-public"

	selectedNode = "volume.kubernetes.io/selected-node"
	boundWait    = 2 * time.Minute
	readyWait    = 8 * time.Minute
)

// movesOf lit les passages gardés dans le cluster.
func movesOf(configs []corev1.ConfigMap) []core.Move {
	out := []core.Move{}
	for _, c := range configs {
		var m core.Move
		if c.Labels[markMove] != "" && json.Unmarshal([]byte(c.Data[moveField]), &m) == nil {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b core.Move) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Bench est ce qu'il faut pour construire un passage dans le cluster lié au
// moment où il commence.
type Bench struct {
	r  *Reader
	s  *session
	ns string
	id string
}

func (r *Reader) Bench(space, id string) (*Bench, error) {
	s, err := r.current()
	if err != nil {
		return nil, err
	}
	return &Bench{r, s, cmp.Or(space, metav1.NamespaceDefault), id}, nil
}

func (b *Bench) tags() map[string]string { return owned(map[string]string{markMove: b.id}) }

// Taken dit ce qui porte déjà un nom dans l'espace, vide si rien.
func (b *Bench) Taken(ctx context.Context, services, addresses, secrets, configs, claims []string) ([]string, error) {
	out := []string{}
	get := metav1.GetOptions{}
	add := func(what, name string, err error) error {
		if err == nil {
			out = append(out, what+" « "+name+" » existe déjà dans l'espace "+b.ns+".")
		}
		if err == nil || apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	c := b.s.api.CoreV1()
	for _, n := range services {
		if err := b.s.vacant(ctx, b.ns, n); err != nil {
			if err = add("Un service", n, nil); err != nil {
				return nil, err
			}
		}
	}
	for _, list := range []struct {
		what  string
		names []string
		get   func(string) error
	}{
		{"L'adresse", addresses, func(n string) error { _, err := c.Services(b.ns).Get(ctx, n, get); return err }},
		{"Le secret", secrets, func(n string) error { _, err := b.s.secretMeta(ctx, b.ns, n); return err }},
		{"Le fichier", configs, func(n string) error { _, err := c.ConfigMaps(b.ns).Get(ctx, n, get); return err }},
		{"Le volume", claims, func(n string) error { _, err := c.PersistentVolumeClaims(b.ns).Get(ctx, n, get); return err }},
	} {
		for _, n := range list.names {
			if err := add(list.what, n, list.get(n)); err != nil {
				return nil, refusalOf(err)
			}
		}
	}
	return out, nil
}

// Open crée l'espace s'il manque, et dit s'il est neuf.
func (b *Bench) Open(ctx context.Context) (bool, error) {
	made := undo{}
	err := b.s.space(ctx, b.ns, &made)
	return len(made) > 0, refusalOf(err)
}

// Save retient l'état d'un passage.
func (b *Bench) Save(ctx context.Context, m core.Move) error {
	m.Busy, m.Step, m.Percent = false, "", 0
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	x := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: movePart + m.ID, Namespace: b.ns, Labels: b.tags()}, Data: map[string]string{moveField: string(raw)}}
	api := b.s.api.CoreV1().ConfigMaps(b.ns)
	if _, err = api.Update(ctx, x, update); apierrors.IsNotFound(err) {
		_, err = api.Create(ctx, x, create)
	}
	b.s.soon()
	return refusalOf(err)
}

// Secret, File et Claim créent ce dont les services déplacés ont besoin.
func (b *Bench) Secret(ctx context.Context, name, key string, value []byte) error {
	_, err := b.s.api.CoreV1().Secrets(b.ns).Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: b.ns, Labels: b.tags()}, Data: map[string][]byte{key: value}}, create)
	return refusalOf(err)
}

func (b *Bench) File(ctx context.Context, name, key string, value []byte) error {
	x := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: b.ns, Labels: b.tags()}}
	if utf8.Valid(value) {
		x.Data = map[string]string{key: string(value)}
	} else {
		x.BinaryData = map[string][]byte{key: value}
	}
	_, err := b.s.api.CoreV1().ConfigMaps(b.ns).Create(ctx, x, create)
	return refusalOf(err)
}

// Claim crée un volume et rend son dossier sur le serveur. Il est placé tout de
// suite, sans attendre qu'un pod le demande.
func (b *Bench) Claim(ctx context.Context, name string, size int64) (string, error) {
	nodes, err := b.s.api.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", refusalOf(err)
	}
	if len(nodes.Items) != 1 {
		return "", core.Refusal("Le cluster doit tenir sur ce seul serveur.")
	}
	api := b.s.api.CoreV1().PersistentVolumeClaims(b.ns)
	if err := b.s.claim(ctx, b.ns, core.Mount{Source: name, Size: size}, &undo{}); err != nil {
		return "", refusalOf(err)
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": b.tags(), "annotations": map[string]string{selectedNode: nodes.Items[0].Name}}})
	if err != nil {
		return "", err
	}
	if _, err := api.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: manager}); err != nil {
		return "", refusalOf(err)
	}
	ctx, cancel := context.WithTimeout(ctx, boundWait)
	defer cancel()
	for {
		if folder, err := b.Folder(ctx, name); err != nil || folder != "" {
			return folder, err
		}
		if !breathe(ctx, time.Second) {
			return "", core.Refusal("Kubernetes n'a pas créé le volume " + name + " en 2 minutes.")
		}
	}
}

// Reserve demande un volume, sans attendre : il naîtra avec le premier pod.
func (b *Bench) Reserve(ctx context.Context, name string, size int64) error {
	if err := b.s.claim(ctx, b.ns, core.Mount{Source: name, Size: size}, &undo{}); err != nil {
		return refusalOf(err)
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": b.tags()}})
	if err != nil {
		return err
	}
	_, err = b.s.api.CoreV1().PersistentVolumeClaims(b.ns).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: manager})
	return refusalOf(err)
}

// Folder rend le dossier du serveur où vit un volume, vide s'il n'est pas prêt.
func (b *Bench) Folder(ctx context.Context, claim string) (string, error) {
	c, err := b.s.api.CoreV1().PersistentVolumeClaims(b.ns).Get(ctx, claim, metav1.GetOptions{})
	if err != nil {
		return "", refusalOf(err)
	}
	if c.Status.Phase != corev1.ClaimBound {
		return "", nil
	}
	v, err := b.s.api.CoreV1().PersistentVolumes().Get(ctx, c.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return "", refusalOf(err)
	}
	switch {
	case v.Spec.HostPath != nil:
		return v.Spec.HostPath.Path, nil
	case v.Spec.Local != nil:
		return v.Spec.Local.Path, nil
	}
	return "", core.Refusal("Le stockage de ce cluster n'est pas un dossier de ce serveur : Nexora ne sait pas y copier de données.")
}

func breathe(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Build crée un service, sans aucune réplique. probed est vrai si le premier
// port est sûrement ouvert : l'attendre a alors un sens.
func (b *Bench) Build(ctx context.Context, p core.Blueprint, d core.Draft, probed bool, auth *core.RegistryAuth) (string, error) {
	made := undo{}
	d.Replicas = 0
	id, err := b.s.build(ctx, d, auth, func(m *metav1.ObjectMeta, t *corev1.PodTemplateSpec) {
		m.Labels[markMove] = b.id
		if p.Print != "" {
			m.Annotations = map[string]string{markService: p.Name, markReplicas: strconv.Itoa(p.Replicas)}
		}
		shape(p, t, probed)
	}, &made)
	if err != nil {
		made.run(ctx)
	}
	return id, refusalOf(err)
}

// shape reporte ce que l'écran de création ne propose pas.
func shape(p core.Blueprint, t *corev1.PodTemplateSpec, probed bool) {
	c, spec := &t.Spec.Containers[0], &t.Spec
	c.Command, c.WorkingDir, c.TTY, c.Stdin = p.Entrypoint, p.Dir, p.TTY, p.Stdin
	if !probed {
		c.ReadinessProbe = nil
	}
	if core.ValidKubeName(p.Hostname) {
		spec.Hostname = p.Hostname
	}
	for _, h := range p.Hosts {
		if ip, names, ok := strings.Cut(h, " "); ok {
			spec.HostAliases = append(spec.HostAliases, corev1.HostAlias{IP: ip, Hostnames: strings.Fields(names)})
		}
	}
	if p.Grace > 0 {
		s := int64(p.Grace.Round(time.Second).Seconds())
		spec.TerminationGracePeriodSeconds = &s
	}
	safe := &corev1.SecurityContext{}
	user, group, _ := strings.Cut(p.User, ":")
	if n, err := strconv.ParseInt(user, 10, 64); err == nil {
		safe.RunAsUser = &n
	}
	if n, err := strconv.ParseInt(group, 10, 64); err == nil {
		safe.RunAsGroup = &n
	}
	if p.ReadOnly {
		safe.ReadOnlyRootFilesystem = &p.ReadOnly
	}
	if no := false; p.NoNewPrivileges {
		safe.AllowPrivilegeEscalation = &no
	}
	if len(p.CapAdd)+len(p.CapDrop) > 0 {
		safe.Capabilities = &corev1.Capabilities{Add: capsOf(p.CapAdd), Drop: capsOf(p.CapDrop)}
	}
	if *safe != (corev1.SecurityContext{}) {
		c.SecurityContext = safe
	}
	if len(p.Groups) > 0 {
		spec.SecurityContext = &corev1.PodSecurityContext{SupplementalGroups: p.Groups}
	}
	if p.Reserved != (core.Limits{}) {
		c.Resources.Requests = corev1.ResourceList{}
		if p.Reserved.CPUs > 0 {
			c.Resources.Requests[corev1.ResourceCPU] = *resource.NewMilliQuantity(int64(p.Reserved.CPUs*1000+0.5), resource.DecimalSI)
		}
		if p.Reserved.MemoryBytes > 0 {
			c.Resources.Requests[corev1.ResourceMemory] = *resource.NewQuantity(p.Reserved.MemoryBytes, resource.BinarySI)
		}
	}
	health(p.Health, c)
	for _, m := range p.Mounts {
		for i, at := range c.VolumeMounts {
			if at.MountPath != m.Target {
				continue
			}
			c.VolumeMounts[i].SubPath = m.Subpath
			for _, v := range spec.Volumes {
				if v.Name == at.Name && v.EmptyDir != nil && m.Size > 0 {
					v.EmptyDir.SizeLimit = resource.NewQuantity(m.Size, resource.BinarySI)
				}
			}
		}
	}
	for _, f := range p.Secrets {
		// Un compte autre que root ne lirait pas un fichier réservé à son propriétaire.
		if f.Mode == 0 || f.UID != "0" && f.UID != "" {
			continue
		}
		for _, at := range c.VolumeMounts {
			for _, v := range spec.Volumes {
				if at.MountPath == f.Path && v.Name == at.Name && v.Secret != nil {
					mode := int32(f.Mode)
					v.Secret.DefaultMode = &mode
				}
			}
		}
	}
}

func capsOf(list []string) []corev1.Capability {
	out := []corev1.Capability{}
	for _, c := range list {
		out = append(out, corev1.Capability(strings.TrimPrefix(strings.ToUpper(c), "CAP_")))
	}
	return out
}

// health reprend le contrôle de santé de Docker : il dit quand le service est
// prêt, et le relance quand il ne répond plus.
func health(h *core.Health, c *corev1.Container) {
	if h == nil || len(h.Test) < 2 {
		return
	}
	run := h.Test[1:]
	if h.Test[0] == "CMD-SHELL" {
		run = []string{"/bin/sh", "-c", h.Test[1]}
	}
	seconds := func(d time.Duration) int32 { return max(1, int32(d.Round(time.Second).Seconds())) }
	probe := func(every time.Duration, tries int) *corev1.Probe {
		return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: run}},
			PeriodSeconds: seconds(every), TimeoutSeconds: seconds(h.Timeout), FailureThreshold: int32(max(1, tries))}
	}
	c.LivenessProbe, c.ReadinessProbe = probe(h.Interval, h.Retries), probe(min(h.Interval, 10*time.Second), h.Retries)
	// Le démarrage a droit à son délai, plus les essais qui auraient suivi.
	const quick = 5 * time.Second
	c.StartupProbe = probe(quick, int((h.StartPeriod+h.Interval*time.Duration(h.Retries))/quick)+1)
}

// Passage donne un nom dans l'espace à un service resté sur Docker.
func (b *Bench) Passage(ctx context.Context, p core.PassageSpec) (string, error) {
	return place(b.ns, p.Order.Name), b.s.passage(ctx, b.ns, p)
}

func (b *Bench) DropPassage(ctx context.Context, id string) error {
	_, name, _ := strings.Cut(id, "/")
	err := b.s.api.CoreV1().Services(b.ns).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return refusalOf(err)
}

// Scale règle le nombre de répliques d'un service.
func (b *Bench) Scale(ctx context.Context, name string, n int) error {
	raw, err := json.Marshal(map[string]any{"spec": map[string]any{"replicas": n}})
	if err != nil {
		return err
	}
	defer b.s.soon()
	_, err = b.s.api.AppsV1().Deployments(b.ns).Patch(ctx, name, types.MergePatchType, raw, metav1.PatchOptions{FieldManager: manager})
	if apierrors.IsNotFound(err) {
		return core.Refusal("Le service " + place(b.ns, name) + " a disparu de Kubernetes.")
	}
	return refusalOf(err)
}

func (b *Bench) pods(ctx context.Context, name string) ([]corev1.Pod, error) {
	list, err := b.s.api.CoreV1().Pods(b.ns).List(ctx, metav1.ListOptions{LabelSelector: labelInstance + "=" + name})
	if err != nil {
		return nil, refusalOf(err)
	}
	return list.Items, nil
}

// NPM ouvre l'API d'un NPM du passage, sans attendre qu'il serve des visiteurs.
func (b *Bench) NPM(ctx context.Context, name, token string) (npm.API, error) {
	pods, err := b.pods(ctx, name)
	if err != nil {
		return npm.API{}, err
	}
	for _, p := range pods {
		for _, c := range p.Status.ContainerStatuses {
			if runs(p, c.Name) {
				return b.s.npmIn(b.ns, p.Name, c.Name, token), nil
			}
		}
	}
	return npm.API{}, core.ErrNPMAsleep
}

// Reroute fait relire sans attendre les redirections des NPM du cluster.
func (b *Bench) Reroute() { b.s.reroute() }

// Emptied attend que plus aucun pod de ces services n'existe.
func (b *Bench) Emptied(ctx context.Context, names []string) error {
	ctx, cancel := context.WithTimeout(ctx, readyWait)
	defer cancel()
	for _, n := range names {
		for {
			pods, err := b.pods(ctx, n)
			if err != nil {
				return err
			}
			if len(pods) == 0 {
				break
			}
			if !breathe(ctx, time.Second) {
				return core.Refusal("Le pod " + pods[0].Name + " ne s'arrête pas.")
			}
		}
	}
	return nil
}

// Ready attend que toutes les répliques d'un service soient prêtes. Il renonce
// plus tôt quand le service s'arrête en boucle.
func (b *Bench) Ready(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, readyWait)
	defer cancel()
	why := ""
	for {
		d, err := b.s.api.AppsV1().Deployments(b.ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if ctx.Err() != nil {
				return late(name, why)
			}
			return refusalOf(err)
		}
		if d.Status.ObservedGeneration >= d.Generation && d.Spec.Replicas != nil && d.Status.ReadyReplicas >= *d.Spec.Replicas {
			return nil
		}
		pods, err := b.pods(ctx, name)
		if err != nil {
			return late(name, why)
		}
		for _, p := range pods {
			t := podTask(p)
			if t.Error != "" {
				why = t.Error
			}
			// Quelques arrêts sont normaux : une base met du temps à accepter ses clients.
			if len(p.Status.ContainerStatuses) > 0 && p.Status.ContainerStatuses[0].RestartCount >= 6 {
				return late(name, why)
			}
		}
		if !breathe(ctx, time.Second) {
			return late(name, why)
		}
	}
}

func late(name, why string) error {
	return core.Refusal("Le service " + name + " ne démarre pas dans Kubernetes. " + cmp.Or(why, "Regardez ses logs."))
}

// Publish ouvre les ports publics d'un service.
func (b *Bench) Publish(ctx context.Context, name string, ports []core.DraftPort) error {
	x := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: publicName(name), Namespace: b.ns, Labels: b.tags()}, Spec: corev1.ServiceSpec{
		Type: corev1.ServiceTypeLoadBalancer, Selector: map[string]string{labelName: name, labelInstance: name},
		// Garder l'adresse de chaque visiteur.
		ExternalTrafficPolicy: corev1.ServiceExternalTrafficPolicyLocal,
	}}
	for _, p := range ports {
		x.Spec.Ports = append(x.Spec.Ports, corev1.ServicePort{Name: p.Protocol + "-" + strconv.Itoa(p.Published), Port: int32(p.Published),
			TargetPort: intstr.FromInt32(int32(p.Target)), Protocol: corev1.Protocol(strings.ToUpper(p.Protocol))})
	}
	api := b.s.api.CoreV1().Services(b.ns)
	if _, err := api.Create(ctx, x, create); err != nil && !apierrors.IsAlreadyExists(err) {
		return refusalOf(err)
	}
	for range 90 {
		s, err := api.Get(ctx, x.Name, metav1.GetOptions{})
		if err != nil {
			return refusalOf(err)
		}
		if len(s.Status.LoadBalancer.Ingress) > 0 {
			return nil
		}
		if !breathe(ctx, time.Second) {
			break
		}
	}
	return core.Refusal("Kubernetes n'a pas ouvert les ports publics de " + name + ". Un autre programme les tient, ou ce cluster n'a pas de répartiteur de charge.")
}

func publicName(name string) string {
	return strings.TrimRight(name[:min(len(name), 63-len(publicPart))], "-") + publicPart
}

// Unpublish ferme ces ports et attend que le serveur les ait rendus.
func (b *Bench) Unpublish(ctx context.Context, name string) error {
	api := b.s.api.CoreV1().Services(b.ns)
	if err := api.Delete(ctx, publicName(name), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return refusalOf(err)
	}
	for range 60 {
		if _, err := api.Get(ctx, publicName(name), metav1.GetOptions{}); apierrors.IsNotFound(err) {
			return nil
		}
		if !breathe(ctx, time.Second) {
			break
		}
	}
	return core.Refusal("Kubernetes ne rend pas les ports publics de " + name + ".")
}

// Address rend l'adresse fixe d'un service, que Docker sait joindre aussi.
func (b *Bench) Address(ctx context.Context, name string) (string, error) {
	s, err := b.s.api.CoreV1().Services(b.ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", refusalOf(err)
	}
	return s.Spec.ClusterIP, nil
}

// Clear retire tout ce que le passage a créé, volumes compris.
func (b *Bench) Clear(ctx context.Context, fresh bool, names []string) error {
	background, mine := metav1.DeletePropagationBackground, metav1.ListOptions{LabelSelector: markMove + "=" + b.id}
	o := metav1.DeleteOptions{PropagationPolicy: &background}
	core1 := b.s.api.CoreV1()
	if err := b.s.api.AppsV1().Deployments(b.ns).DeleteCollection(ctx, o, mine); err != nil {
		return refusalOf(err)
	}
	if err := b.Emptied(ctx, names); err != nil {
		return err
	}
	for _, n := range names {
		for _, x := range []string{n, publicName(n)} {
			s, err := core1.Services(b.ns).Get(ctx, x, metav1.GetOptions{})
			if err == nil && s.Spec.Selector[labelInstance] == n {
				err = core1.Services(b.ns).Delete(ctx, x, metav1.DeleteOptions{})
			}
			if err != nil && !apierrors.IsNotFound(err) {
				return refusalOf(err)
			}
		}
	}
	if err := core1.PersistentVolumeClaims(b.ns).DeleteCollection(ctx, o, mine); err != nil {
		return refusalOf(err)
	}
	if err := core1.Secrets(b.ns).DeleteCollection(ctx, o, mine); err != nil {
		return refusalOf(err)
	}
	if err := core1.ConfigMaps(b.ns).DeleteCollection(ctx, o, mine); err != nil {
		return refusalOf(err)
	}
	defer b.s.soon()
	if fresh && b.bare(ctx) {
		return refusalOf(core1.Namespaces().Delete(ctx, b.ns, metav1.DeleteOptions{}))
	}
	return nil
}

// bare dit si plus rien ne vit dans l'espace. Au moindre doute, il reste.
func (b *Bench) bare(ctx context.Context) bool {
	r, err := b.s.read(ctx)
	if err != nil {
		return false
	}
	here := func(name string) bool { ns, _, _ := strings.Cut(name, "/"); return ns == b.ns }
	k := r.kube
	return !slices.ContainsFunc(k.Services, func(x core.Service) bool { return here(x.Name) }) &&
		!slices.ContainsFunc(k.Passages, func(x core.Passage) bool { return here(x.ID) }) &&
		!slices.ContainsFunc(append(slices.Clone(k.Secrets), k.Configs...), func(x core.Sealed) bool {
			return here(x.Name) && !strings.HasPrefix(path.Base(x.Name), "nexora-registre-")
		})
}

// Forget oublie un passage terminé. Ce qu'il a créé devient ordinaire.
func (b *Bench) Forget(ctx context.Context) error {
	defer b.s.soon()
	return refusalOf(b.s.api.CoreV1().ConfigMaps(b.ns).Delete(ctx, movePart+b.id, metav1.DeleteOptions{}))
}
