package kube

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

// Kubernetes remplace le contenu d'un ConfigMap sans garder l'ancien. Nexora
// en fait donc une copie, « nom.v1 », avant chaque changement. Ces copies
// disparaissent avec l'original.
const (
	markVersion  = "nexora.io/version"  // numéro du contenu
	markOriginal = "nexora.io/original" // nom de l'original, sur une copie
	markSince    = "nexora.io/depuis"   // date du contenu copié
)

var _ core.ConfigKeeper = (*Reader)(nil)

func mapVersion(c corev1.ConfigMap) int {
	n, _ := strconv.Atoi(c.Annotations[markVersion])
	return max(n, 1)
}

// HasConfig dit si un fichier de configuration vit dans Kubernetes.
func (r *Reader) HasConfig(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.link != nil && slices.ContainsFunc(r.last.Configs, func(x core.Sealed) bool { return x.ID == id })
}

func (r *Reader) configMap(ctx context.Context, id string) (*session, *corev1.ConfigMap, error) {
	r.mu.Lock()
	i := slices.IndexFunc(r.last.Configs, func(x core.Sealed) bool { return x.ID == id })
	if r.link == nil || i < 0 {
		r.mu.Unlock()
		return nil, nil, core.ErrNotFound
	}
	s, full := r.link, r.last.Configs[i].Name
	r.mu.Unlock()
	ns, name, _ := strings.Cut(full, "/")
	m, err := s.api.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
	return s, m, refusalOf(err)
}

// copies liste les versions gardées, la plus récente d'abord.
func (s *session) copies(ctx context.Context, m *corev1.ConfigMap) ([]corev1.ConfigMap, error) {
	list, err := s.api.CoreV1().ConfigMaps(m.Namespace).List(ctx, metav1.ListOptions{LabelSelector: markOwner + "=" + manager})
	if err != nil {
		return nil, refusalOf(err)
	}
	out := slices.DeleteFunc(list.Items, func(c corev1.ConfigMap) bool { return c.Annotations[markOriginal] != m.Name })
	slices.SortFunc(out, func(a, b corev1.ConfigMap) int { return cmp.Compare(mapVersion(b), mapVersion(a)) })
	return out, nil
}

func (r *Reader) ReadConfig(ctx context.Context, id, key string) (core.ConfigFile, error) {
	var out core.ConfigFile
	s, m, err := r.configMap(ctx, id)
	if err != nil {
		return out, err
	}
	keys := sortedKeys(m.Data)
	if len(keys) == 0 {
		return out, core.Refusal("Ce fichier n'est pas du texte. Il ne s'affiche pas ici.")
	}
	key = cmp.Or(key, keys[0])
	if _, ok := m.Data[key]; !ok {
		return out, core.ErrNotFound
	}
	old, err := s.copies(ctx, m)
	if err != nil {
		return out, err
	}
	out = core.ConfigFile{Name: place(m.Namespace, m.Name), Key: key, Keys: keys, Version: mapVersion(*m), Content: m.Data[key], Older: []core.ConfigVersion{}}
	for _, c := range old {
		text, ok := c.Data[key]
		if !ok {
			continue
		}
		at, err := time.Parse(time.RFC3339, c.Annotations[markSince])
		if err != nil {
			at = c.CreationTimestamp.Time
		}
		out.Older = append(out.Older, core.ConfigVersion{Version: mapVersion(c), At: at, Content: text})
	}
	return out, nil
}

func (r *Reader) WriteConfig(ctx context.Context, id string, o core.ConfigOrder) (core.SecretChange, error) {
	none := core.SecretChange{Relaunched: []string{}, Failed: []string{}}
	s, m, err := r.configMap(ctx, id)
	if err != nil {
		return none, err
	}
	if o.Content != nil {
		if err := s.revise(ctx, m, o); err != nil {
			return none, err
		}
	}
	defer s.soon()
	return r.again(ctx, o.Services), nil
}

func (s *session) revise(ctx context.Context, m *corev1.ConfigMap, o core.ConfigOrder) error {
	now, ok := m.Data[o.Key]
	switch {
	case !ok:
		return core.ErrNotFound
	case mapVersion(*m) != o.Base:
		return core.ErrMovedOn
	case now == *o.Content:
		return core.Refusal("Le contenu n'a pas changé.")
	case m.Immutable != nil && *m.Immutable:
		return core.Refusal("Ce fichier est marqué comme définitif dans Kubernetes. Il ne peut qu'être remplacé par un autre.")
	case m.Labels["app.kubernetes.io/managed-by"] == "Helm":
		return core.Refusal("Ce fichier appartient à une application du catalogue : la prochaine mise à jour effacerait la modification. Changez-le dans ses réglages, page Kubernetes.")
	}
	api := s.api.CoreV1().ConfigMaps(m.Namespace)
	n := mapVersion(*m)
	kept := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: fmt.Sprintf("%s.v%d", m.Name[:min(len(m.Name), 240)], n), Namespace: m.Namespace, Labels: owned(nil),
		Annotations:     map[string]string{markOriginal: m.Name, markVersion: strconv.Itoa(n), markSince: sealed(m.ObjectMeta).UpdatedAt.UTC().Format(time.RFC3339)},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: m.Name, UID: m.UID}},
	}, Data: maps.Clone(m.Data), BinaryData: m.BinaryData}
	_, err := api.Create(ctx, kept, create)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return refusalOf(err)
	}
	fresh := err == nil
	if m.Annotations == nil {
		m.Annotations = map[string]string{}
	}
	m.Annotations[markVersion] = strconv.Itoa(n + 1)
	m.Data[o.Key] = *o.Content
	// Kubernetes refuse si le fichier a changé depuis la lecture.
	if _, err := api.Update(ctx, m, metav1.UpdateOptions{FieldManager: manager}); err != nil {
		if fresh {
			_ = api.Delete(ctx, kept.Name, metav1.DeleteOptions{})
		}
		if apierrors.IsConflict(err) {
			return core.ErrMovedOn
		}
		return refusalOf(err)
	}
	if old, err := s.copies(ctx, m); err == nil {
		for _, c := range old[min(len(old), core.KeptVersions):] {
			_ = api.Delete(ctx, c.Name, metav1.DeleteOptions{})
		}
	}
	return nil
}
