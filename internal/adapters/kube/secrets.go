package kube

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/LeoMa33/nexora/internal/core"
)

var secretKind = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

// secretMeta lit un secret sans demander sa valeur.
func (s *session) secretMeta(ctx context.Context, ns, name string) (*metav1.PartialObjectMetadata, error) {
	return s.meta.Resource(secretKind).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
}

// keysOf lit le nom des entrées dans l'historique que Kubernetes tient de
// chaque champ : la valeur n'y figure pas.
func keysOf(fields []metav1.ManagedFieldsEntry) []string {
	out := []string{}
	for _, f := range fields {
		if f.FieldsV1 == nil {
			continue
		}
		var tree map[string]json.RawMessage
		if json.Unmarshal(f.FieldsV1.GetRawBytes(), &tree) != nil {
			continue
		}
		for _, part := range []string{"f:data", "f:stringData"} {
			var data map[string]json.RawMessage
			if json.Unmarshal(tree[part], &data) != nil {
				continue
			}
			for k := range data {
				if name, ok := strings.CutPrefix(k, "f:"); ok && !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// HasSecret dit si un secret vit dans Kubernetes.
func (r *Reader) HasSecret(id string) bool { _, _, ok := r.secret(id); return ok }

func (r *Reader) secret(id string) (*session, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.last.Secrets, func(x core.Sealed) bool { return x.ID == id })
	if r.link == nil || i < 0 {
		return nil, "", false
	}
	return r.link, r.last.Secrets[i].Name, true
}

// ReplaceSecret change une entrée d'un secret, puis relance les services donnés.
func (r *Reader) ReplaceSecret(ctx context.Context, id, key string, value []byte, services []string) (core.SecretChange, error) {
	none := core.SecretChange{Relaunched: []string{}, Failed: []string{}}
	s, full, ok := r.secret(id)
	if !ok {
		return none, core.ErrNotFound
	}
	ns, name, _ := strings.Cut(full, "/")
	m, err := s.secretMeta(ctx, ns, name)
	if err != nil {
		return none, refusalOf(err)
	}
	keys := keysOf(m.ManagedFields)
	if key == "" && len(keys) == 1 {
		key = keys[0]
	}
	if key == "" {
		return none, core.Refusal("Choisissez l'entrée à remplacer.")
	}
	patch, err := json.Marshal(map[string]any{"data": map[string]string{key: base64.StdEncoding.EncodeToString(value)}})
	if err != nil {
		return none, err
	}
	if _, err := s.api.CoreV1().Secrets(ns).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: manager}); err != nil {
		return none, refusalOf(err)
	}
	return r.ApplySecret(ctx, id, services)
}

func (r *Reader) ApplySecret(ctx context.Context, id string, services []string) (core.SecretChange, error) {
	if s, _, ok := r.secret(id); ok {
		defer s.soon()
	}
	return r.again(ctx, services), nil
}

// again relance des services l'un après l'autre.
func (r *Reader) again(ctx context.Context, services []string) core.SecretChange {
	out := core.SecretChange{Relaunched: []string{}, Failed: []string{}}
	for _, x := range services {
		if err := r.RunService(ctx, x, core.ServiceOrder{Action: core.ActionRestart}); err != nil {
			out.Failed = append(out.Failed, x)
		} else {
			out.Relaunched = append(out.Relaunched, x)
		}
	}
	return out
}

func (r *Reader) CreateSecret(ctx context.Context, o core.SealedOrder) (core.Created, error) {
	var none core.Created
	if err := core.ValidSpace(o.Stack); err != nil {
		return none, err
	}
	if !core.ValidKubeObject(o.Name) {
		return none, core.Refusal("Dans Kubernetes, le nom d'un secret ne contient que des minuscules, des chiffres, des tirets et des points.")
	}
	s, err := r.current()
	if err != nil {
		return none, err
	}
	defer s.soon()
	ns, made := cmp.Or(o.Stack, metav1.NamespaceDefault), undo{}
	if err := s.space(ctx, ns, &made); err != nil {
		return none, refusalOf(err)
	}
	if err := s.file(ctx, ns, true, o.Name, cmp.Or(o.Key, "valeur"), o.Value, &made); err != nil {
		made.run(ctx)
		return none, refusalOf(err)
	}
	return none, nil
}

// outdated liste les services dont un pod a démarré avant le dernier changement
// d'un secret ou d'un fichier qu'il lit.
func outdated(changed time.Time, name string, services []core.Service, first map[string]time.Time, read func(core.Service) []core.FileRef) []string {
	out := []string{}
	for _, x := range services {
		at, ok := first[x.ID]
		if ok && x.Task == nil && at.Before(changed) && slices.ContainsFunc(read(x), func(f core.FileRef) bool { return f.Name == name }) {
			out = append(out, x.ID)
		}
	}
	return out
}
