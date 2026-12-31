package kube

import (
	"context"
	"maps"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	markTrial = "nexora.io/essai-de" // service que cette version remplacera
	markMode  = "nexora.io/essai-mode"
	markStep  = "nexora.io/essai-etape"
	markShare = "nexora.io/essai-part"
	markAuto  = "nexora.io/essai-auto"
	markHalt  = "nexora.io/essai-arret"
)

func trialMarks(t core.Trial) map[string]string {
	return map[string]string{markTrial: t.Of, markMode: string(t.Mode), markStep: string(t.Step),
		markShare: strconv.Itoa(t.Share), markAuto: strconv.FormatBool(t.Auto), markHalt: t.Halted}
}

func trialOf(marks map[string]string) *core.Trial {
	if marks[markTrial] == "" {
		return nil
	}
	share, _ := strconv.Atoi(marks[markShare])
	return &core.Trial{Of: marks[markTrial], Mode: core.TrialMode(marks[markMode]), Step: core.TrialStep(marks[markStep]),
		Share: share, Auto: marks[markAuto] == "true", Halted: marks[markHalt]}
}

// trialCopy copie un déploiement pour sa nouvelle version. Ses pods portent
// d'autres étiquettes : l'adresse de l'ancienne version ne les choisit pas.
func trialCopy(d *appsv1.Deployment, id string, o core.TrialOrder) *appsv1.Deployment {
	name := d.Name + core.TrialSuffix
	tags := map[string]string{labelName: name, labelInstance: name}
	out := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: d.Namespace, Labels: owned(tags),
			Annotations: trialMarks(core.Trial{Of: id, Mode: o.Mode, Step: core.TrialStarting, Auto: o.Auto})},
		Spec: *d.Spec.DeepCopy(),
	}
	out.Spec.Selector = &metav1.LabelSelector{MatchLabels: tags}
	out.Spec.Template.Labels = owned(tags)
	delete(out.Spec.Template.Annotations, markRestart)
	pick(&out.Spec.Template).Image = o.Image
	return out
}

// StartTrial lance la nouvelle version d'un déploiement à côté de lui.
func (r *Reader) StartTrial(ctx context.Context, id string, o core.TrialOrder) (core.Created, error) {
	s, l, err := r.find(id)
	if err != nil {
		return core.Created{}, err
	}
	if l.kind != "Deployment" {
		return core.Created{}, core.Refusal("Ce type de service ne peut pas avoir deux versions à la fois.")
	}
	defer s.soon()
	apps := s.api.AppsV1().Deployments(l.ns)
	d, err := apps.Get(ctx, l.name, metav1.GetOptions{})
	if err != nil {
		return core.Created{}, refusalOf(err)
	}
	next := trialCopy(d, id, o)
	if err := s.vacant(ctx, l.ns, next.Name); err != nil {
		return core.Created{}, err
	}
	if o.Auth != nil {
		name, err := s.pullSecret(ctx, l.ns, *o.Auth)
		if err != nil {
			return core.Created{}, refusalOf(err)
		}
		next.Spec.Template.Spec.ImagePullSecrets = append(next.Spec.Template.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	made, err := apps.Create(ctx, next, create)
	if err != nil {
		return core.Created{}, refusalOf(err)
	}
	return core.Created{ID: idOf(made.UID)}, nil
}

// NoteTrial change les annotations du déploiement, pas celles de ses pods :
// Kubernetes ne relance rien.
func (r *Reader) NoteTrial(ctx context.Context, id string, t core.Trial) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	if l.meta.Annotations[markTrial] == "" {
		return core.ErrNotFound
	}
	defer s.soon()
	marks := maps.Clone(trialMarks(t))
	marks[markTrial] = l.meta.Annotations[markTrial]
	return refusalOf(s.patch(ctx, l, map[string]any{"metadata": map[string]any{"annotations": marks}}))
}
