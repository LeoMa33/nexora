package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// markReplicas garde sur l'objet le nombre de répliques d'avant l'arrêt.
	markReplicas = "nexora.io/repliques"
	// markRestart est l'annotation que « kubectl rollout restart » utilise.
	markRestart = "kubectl.kubernetes.io/restartedAt"
	manager     = "nexora"
)

func refusalOf(err error) error {
	var said core.Refusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &said), errors.Is(err, core.ErrNotFound):
		return err
	case apierrors.IsNotFound(err):
		return core.ErrNotFound
	case apierrors.IsForbidden(err), apierrors.IsInvalid(err), apierrors.IsBadRequest(err), apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return core.Refusal("Kubernetes refuse : " + err.Error())
	}
	return core.Refusal(explain(err))
}

// RunService relance, arrête, remet ou supprime un service.
func (r *Reader) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	defer s.soon()
	switch o.Action {
	case core.ActionRestart:
		if l.kind == "Pod" || l.kind == "Job" {
			return core.Refusal("Kubernetes ne sait pas relancer un pod seul ou une tâche.")
		}
		return refusalOf(s.patch(ctx, l, map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
			"annotations": map[string]string{markRestart: time.Now().Format(time.RFC3339)}}}}}))
	case core.ActionScale:
		if h, err := s.scalerFor(ctx, l); err != nil {
			return refusalOf(err)
		} else if h != nil && o.Replicas > 0 {
			return core.Refusal("Kubernetes règle seul le nombre de répliques de ce service. Changez ses bornes, ou retirez la montée en charge automatique.")
		}
		return s.scale(ctx, l, o.Replicas)
	case core.ActionStop:
		return s.scale(ctx, l, 0)
	case core.ActionStart:
		n, err := strconv.Atoi(l.meta.Annotations[markReplicas])
		if err != nil || n < 1 {
			n = 1
		}
		return s.scale(ctx, l, n)
	case core.ActionRollback:
		return refusalOf(s.rollback(ctx, l))
	case core.ActionRemove:
		return refusalOf(r.remove(ctx, s, l))
	}
	return core.Refusal("Action inconnue.")
}

// soon demande une relecture sans attendre le prochain changement signalé.
func (s *session) soon() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *session) patch(ctx context.Context, l load, change any) error {
	raw, err := json.Marshal(change)
	if err != nil {
		return err
	}
	o, kind, apps := metav1.PatchOptions{FieldManager: manager}, types.StrategicMergePatchType, s.api.AppsV1()
	switch l.kind {
	case "Deployment":
		_, err = apps.Deployments(l.ns).Patch(ctx, l.name, kind, raw, o)
	case "StatefulSet":
		_, err = apps.StatefulSets(l.ns).Patch(ctx, l.name, kind, raw, o)
	case "DaemonSet":
		_, err = apps.DaemonSets(l.ns).Patch(ctx, l.name, kind, raw, o)
	default:
		err = core.Refusal("Ce type d'objet ne se modifie pas une fois lancé.")
	}
	return err
}

func (s *session) scale(ctx context.Context, l load, n int) error {
	if l.kind != "Deployment" && l.kind != "StatefulSet" {
		return core.Refusal("Kubernetes décide seul du nombre de copies de ce service.")
	}
	marks := map[string]any{markReplicas: nil}
	if n == 0 && l.desired > 0 {
		marks[markReplicas] = strconv.Itoa(l.desired)
	}
	return refusalOf(s.patch(ctx, l, map[string]any{"metadata": map[string]any{"annotations": marks}, "spec": map[string]any{"replicas": n}}))
}

// rollback remet la version d'avant, comme « kubectl rollout undo ».
func (s *session) rollback(ctx context.Context, l load) error {
	if l.kind != "Deployment" {
		return core.Refusal("Kubernetes ne garde l'historique complet que pour un déploiement.")
	}
	sets, err := s.api.AppsV1().ReplicaSets(l.ns).List(ctx, metav1.ListOptions{LabelSelector: l.selector})
	if err != nil {
		return err
	}
	mine := slices.DeleteFunc(sets.Items, func(x appsv1.ReplicaSet) bool { o := metav1.GetControllerOf(&x); return o == nil || o.UID != l.uid })
	slices.SortFunc(mine, func(a, b appsv1.ReplicaSet) int { return number(b) - number(a) })
	if len(mine) < 2 {
		return core.Refusal("Kubernetes n'a gardé aucune version précédente de ce service.")
	}
	t := mine[1].Spec.Template
	delete(t.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	d, err := s.api.AppsV1().Deployments(l.ns).Get(ctx, l.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	d.Spec.Template = t
	_, err = s.api.AppsV1().Deployments(l.ns).Update(ctx, d, metav1.UpdateOptions{FieldManager: manager})
	return err
}

func number(s appsv1.ReplicaSet) int { n, _ := strconv.Atoi(s.Annotations[revision]); return n }

// remove supprime un service et ce qui ne servait qu'à le joindre. Ses volumes,
// ses secrets et sa configuration restent.
func (r *Reader) remove(ctx context.Context, s *session, l load) error {
	services, err := s.api.CoreV1().Services(l.ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	loads := r.snapshot(s)
	policy := metav1.DeletePropagationBackground
	o := metav1.DeleteOptions{PropagationPolicy: &policy, Preconditions: &metav1.Preconditions{UID: &l.uid}}
	apps := s.api.AppsV1()
	switch l.kind {
	case "Deployment":
		err = apps.Deployments(l.ns).Delete(ctx, l.name, o)
	case "StatefulSet":
		err = apps.StatefulSets(l.ns).Delete(ctx, l.name, o)
	case "DaemonSet":
		err = apps.DaemonSets(l.ns).Delete(ctx, l.name, o)
	case "Job":
		err = s.api.BatchV1().Jobs(l.ns).Delete(ctx, l.name, o)
	case "CronJob":
		err = s.api.BatchV1().CronJobs(l.ns).Delete(ctx, l.name, o)
	case "Pod":
		err = s.api.CoreV1().Pods(l.ns).Delete(ctx, l.name, o)
	}
	if err != nil {
		return err
	}
	if h, err := s.scalerFor(ctx, l); err == nil && h != nil {
		if err := s.api.AutoscalingV2().HorizontalPodAutoscalers(l.ns).Delete(ctx, h.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("retirer la montée en charge : %w", err)
		}
	}
	for _, x := range services.Items {
		if !picks(x, l.template.Labels) || shared(loads, l, x) {
			continue
		}
		if err := s.api.CoreV1().Services(l.ns).Delete(ctx, x.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("retirer l'adresse %s : %w", x.Name, err)
		}
	}
	return nil
}

// snapshot copie la liste des services, que la lecture suivante remplacera.
func (r *Reader) snapshot(s *session) map[string]load {
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.loads
}

// shared dit si une adresse mène aussi à un autre service.
func shared(loads map[string]load, l load, x corev1.Service) bool {
	for _, other := range loads {
		if other.uid != l.uid && other.ns == l.ns && picks(x, other.template.Labels) {
			return true
		}
	}
	return false
}
