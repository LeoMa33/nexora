package kube

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"
	"sigs.k8s.io/yaml"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	maxSheet  = 100 // objets dans une définition
	lastWrite = "kubectl.kubernetes.io/last-applied-configuration"
)

func gvr(f core.KubeRef) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: f.Group, Version: f.Version, Resource: f.Resource}
}

func (s *session) door(k schema.GroupVersionResource, space string) dynamic.ResourceInterface {
	if space == "" {
		return s.dyn.Resource(k)
	}
	return s.dyn.Resource(k).Namespace(space)
}

// kinds liste les types d'objets du cluster, y compris ceux qu'une application
// a ajoutés. Un groupe en panne n'empêche pas de voir les autres.
func (s *session) kinds() ([]core.KubeKind, error) {
	lists, err := s.disco.ServerPreferredResources()
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return nil, err
	}
	out := []core.KubeKind{}
	for _, l := range lists {
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !slices.Contains(r.Verbs, "list") || !slices.Contains(r.Verbs, "get") || r.Kind == "Event" || gv.Group == "metrics.k8s.io" {
				continue
			}
			out = append(out, core.KubeKind{Group: gv.Group, Version: gv.Version, Resource: r.Name, Kind: r.Kind, Spaced: r.Namespaced})
		}
	}
	slices.SortFunc(out, func(a, b core.KubeKind) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Group, b.Group))
	})
	return out, nil
}

// things ne demande que les noms : aucun contenu ne sort du cluster.
func (s *session) things(ctx context.Context, f core.KubeRef) ([]core.KubeThing, error) {
	list, err := s.meta.Resource(gvr(f)).Namespace(f.Space).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := []core.KubeThing{}
	for _, x := range list.Items {
		out = append(out, core.KubeThing{Space: x.Namespace, Name: x.Name, CreatedAt: x.CreationTimestamp.Time, Owner: ownerOf(x.ObjectMeta)})
	}
	return out, nil
}

func ownerOf(m metav1.ObjectMeta) string {
	if o := metav1.GetControllerOfNoCopy(&m); o != nil {
		return o.Kind + " " + o.Name
	}
	if m.Labels[markOwner] == "Helm" {
		return "Helm " + cmp.Or(m.Annotations["meta.helm.sh/release-name"], m.Name)
	}
	return ""
}

func (s *session) paper(ctx context.Context, f core.KubeRef) (*core.KubePaper, error) {
	x, err := s.door(gvr(f), f.Space).Get(ctx, f.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	owner := ownerOf(metav1.ObjectMeta{Name: x.GetName(), Labels: x.GetLabels(), Annotations: x.GetAnnotations(), OwnerReferences: x.GetOwnerReferences()})
	clean := tidy(x.Object, true)
	shown, at := hide(clean)
	text, err := yaml.Marshal(shown)
	return &core.KubePaper{Text: string(text), Hidden: len(at), Owner: owner}, err
}

// tidy retire ce que Kubernetes écrit pour lui-même. keep garde le numéro de
// version, qui permet de refuser une définition dépassée.
func tidy(o object, keep bool) object {
	x := (&unstructured.Unstructured{Object: o}).DeepCopy()
	delete(x.Object, "status")
	m, _ := x.Object["metadata"].(object)
	for _, k := range []string{"managedFields", "uid", "creationTimestamp", "selfLink", "ownerReferences", "deletionTimestamp", "deletionGracePeriodSeconds"} {
		delete(m, k)
	}
	if !keep {
		delete(m, "resourceVersion")
		delete(m, "generation")
	}
	if notes, ok := m["annotations"].(object); ok {
		delete(notes, lastWrite)
		if len(notes) == 0 {
			delete(m, "annotations")
		}
	}
	return x.Object
}

// sheetItem est un objet d'une définition, prêt à partir.
type sheetItem struct {
	want  *unstructured.Unstructured
	was   *unstructured.Unstructured // nil s'il n'existe pas
	door  dynamic.ResourceInterface  // nil si son type n'existe pas encore
	notes []string
	early bool // son espace ou son type naît dans la même définition
}

func parse(text string) ([]*unstructured.Unstructured, error) {
	r := utilyaml.NewYAMLReader(newLines(text))
	out := []*unstructured.Unstructured{}
	for {
		doc, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, core.Refusal("Ce texte n'est pas du YAML lisible : " + err.Error())
		}
		var o object
		if err := yaml.UnmarshalStrict(doc, &o); err != nil {
			return nil, core.Refusal("Ce texte n'est pas du YAML lisible : " + err.Error())
		}
		if len(o) == 0 {
			continue
		}
		list := []any{o}
		if items, ok := o["items"].([]any); ok && strings.HasSuffix(fmt.Sprint(o["kind"]), "List") {
			list = items
		}
		for _, x := range list {
			o, ok := x.(object)
			if !ok {
				return nil, core.Refusal("Un élément de la liste n'est pas un objet.")
			}
			u := &unstructured.Unstructured{Object: o}
			if u.GetKind() == "" || u.GetAPIVersion() == "" || u.GetName() == "" {
				return nil, core.Refusal(fmt.Sprintf("L'objet n° %d doit avoir un « apiVersion », un « kind » et un « metadata.name ».", len(out)+1))
			}
			out = append(out, u)
		}
	}
	if len(out) == 0 {
		return nil, core.Refusal("Cette définition ne contient aucun objet.")
	}
	if len(out) > maxSheet {
		return nil, core.Refusal(fmt.Sprintf("Cette définition contient %d objets, Nexora en accepte %d à la fois.", len(out), maxSheet))
	}
	return out, nil
}

// prepare compare une définition au cluster, sans rien y écrire.
func (s *session) prepare(ctx context.Context, text string) ([]sheetItem, string, error) {
	docs, err := parse(text)
	if err != nil {
		return nil, "", err
	}
	groups, err := restmapper.GetAPIGroupResources(s.disco)
	if err != nil {
		return nil, "", err
	}
	mapper := restmapper.NewDiscoveryRESTMapper(groups)
	spaces, kinds := map[string]bool{}, map[string]bool{} // nés dans cette définition
	for _, d := range docs {
		switch d.GetKind() {
		case "Namespace":
			spaces[d.GetName()] = true
		case "CustomResourceDefinition":
			kind, _, _ := unstructured.NestedString(d.Object, "spec", "names", "kind")
			group, _, _ := unstructured.NestedString(d.Object, "spec", "group")
			kinds[group+"/"+kind] = true
		}
	}
	sum := sha256.New()
	io.WriteString(sum, text)
	out, seen := []sheetItem{}, map[string]bool{}
	for _, d := range docs {
		it := sheetItem{want: d}
		title := d.GetKind() + " " + d.GetName()
		k := d.GroupVersionKind()
		m, err := mapper.RESTMapping(k.GroupKind(), k.Version)
		if err != nil {
			if !meta.IsNoMatchError(err) || !kinds[k.Group+"/"+k.Kind] {
				return nil, "", core.Refusal("Ce cluster ne connaît pas « " + d.GetKind() + " » en version " + d.GetAPIVersion() + ".")
			}
			it.early = true
			out = append(out, it)
			continue
		}
		space := ""
		if m.Scope.Name() == meta.RESTScopeNameNamespace {
			if space = d.GetNamespace(); space == "" {
				space = metav1.NamespaceDefault
				it.notes = append(it.notes, "Aucun espace de noms n'est indiqué : il ira dans « default ».")
			}
			d.SetNamespace(space)
		} else {
			d.SetNamespace("")
		}
		key := m.Resource.String() + "/" + place(space, d.GetName())
		if seen[key] {
			return nil, "", core.Refusal(title + " figure deux fois.")
		}
		seen[key] = true
		it.door = s.door(m.Resource, space)
		was, err := it.door.Get(ctx, d.GetName(), metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			it.early = spaces[space]
			if d.GetResourceVersion() != "" {
				return nil, "", core.Refusal(title + " n'existe plus dans le cluster. Retirez « resourceVersion » pour le recréer.")
			}
			fmt.Fprintln(sum, key, "absent")
		case err != nil:
			return nil, "", err
		default:
			it.was = was
			if err := current(d, was, title); err != nil {
				return nil, "", err
			}
			// L'état d'un objet change sans cesse : seuls ses réglages comptent.
			fmt.Fprintln(sum, key, was.GetUID(), stamp(was))
		}
		old := object{}
		if it.was != nil {
			old = it.was.Object
		}
		if d.Object, err = unveil(d.Object, old); err != nil {
			return nil, "", err
		}
		out = append(out, it)
	}
	return out, hex.EncodeToString(sum.Sum(nil)), nil
}

func stamp(x *unstructured.Unstructured) string {
	if g := x.GetGeneration(); g > 0 {
		return strconv.FormatInt(g, 10)
	}
	return x.GetResourceVersion()
}

// current refuse d'écraser un objet modifié depuis sa lecture.
func current(want, was *unstructured.Unstructured, title string) error {
	if want.GetResourceVersion() == "" {
		return nil
	}
	if want.GetResourceVersion() != was.GetResourceVersion() && (want.GetGeneration() == 0 || want.GetGeneration() != was.GetGeneration()) {
		return core.Refusal(title + " a changé depuis que vous l'avez ouvert. Rouvrez sa définition pour partir de ses réglages actuels.")
	}
	want.SetResourceVersion(was.GetResourceVersion())
	return nil
}

// send crée, remplace ou complète un objet. dry le fait vérifier par
// Kubernetes sans rien enregistrer.
func (it sheetItem) send(ctx context.Context, dry bool) (*unstructured.Unstructured, error) {
	all := []string{}
	if dry {
		all = []string{metav1.DryRunAll}
	}
	want := it.want.DeepCopy()
	switch {
	case it.was == nil:
		return it.door.Create(ctx, want, metav1.CreateOptions{FieldManager: manager, DryRun: all})
	case want.GetResourceVersion() != "":
		// Ouvert dans Nexora : ce qui a été effacé du texte doit disparaître.
		want.SetUID(it.was.GetUID())
		want.SetOwnerReferences(it.was.GetOwnerReferences())
		if status, ok := it.was.Object["status"]; ok {
			want.Object["status"] = status
		}
		return it.door.Update(ctx, want, metav1.UpdateOptions{FieldManager: manager, DryRun: all})
	}
	delete(want.Object, "status")
	want.SetManagedFields(nil)
	return it.door.Apply(ctx, want.GetName(), want, metav1.ApplyOptions{FieldManager: manager, Force: true, DryRun: all})
}

func (s *session) review(ctx context.Context, text string) (*core.KubeReview, error) {
	items, print, err := s.prepare(ctx, text)
	if err != nil {
		return nil, err
	}
	out := &core.KubeReview{Edits: []core.KubeEdit{}, Print: print}
	for _, it := range items {
		e := core.KubeEdit{Kind: it.want.GetKind(), Space: it.want.GetNamespace(), Name: it.want.GetName(), Action: "create", Notes: append([]string{}, it.notes...), Risks: risks(it.want.Object)}
		next := it.want.Object
		if it.early {
			e.Notes = append(e.Notes, "Kubernetes ne peut pas encore vérifier cet objet : il dépend d'un autre, créé par la même définition.")
		} else {
			got, err := it.send(ctx, true)
			if err != nil {
				return nil, core.Refusal(e.Kind + " " + e.Name + " : " + refusalOf(err).Error())
			}
			next = got.Object
		}
		after := tidy(next, false)
		shown, at := hide(after)
		if it.was != nil {
			e.Action = "update"
			before := tidy(it.was.Object, false)
			if same(before, after) {
				e.Action = "none"
			}
			old, had := hide(before)
			e.Before = yamlOf(old)
			if turned(had, at) {
				e.Notes = append(e.Notes, "Une valeur masquée change.")
			}
		}
		e.After = yamlOf(shown)
		out.Edits = append(out.Edits, e)
	}
	return out, nil
}

func yamlOf(o object) string {
	text, err := yaml.Marshal(o)
	if err != nil {
		return ""
	}
	return string(text)
}

// apply suit l'ordre du texte. Au premier refus, il s'arrête et dit ce qui est
// déjà passé : Kubernetes n'a pas de retour en arrière sur plusieurs objets.
func (s *session) apply(ctx context.Context, sheet core.KubeSheet) error {
	items, print, err := s.prepare(ctx, sheet.Text)
	if err != nil {
		return err
	}
	if print != sheet.Print {
		return core.Refusal("Un de ces objets a changé depuis l'aperçu. Rien n'a été appliqué : refaites l'aperçu.")
	}
	defer s.soon()
	done := []string{}
	for _, it := range items {
		title := it.want.GetKind() + " " + it.want.GetName()
		if it.door == nil {
			if it.door, err = s.late(ctx, it.want); err != nil {
				return partial(title, done, err)
			}
		}
		if _, err := it.send(ctx, false); err != nil {
			return partial(title, done, err)
		}
		done = append(done, title)
	}
	return nil
}

func partial(title string, done []string, err error) error {
	said := title + " : " + refusalOf(err).Error()
	if len(done) > 0 {
		said += " Déjà appliqué : " + strings.Join(done, ", ") + "."
	}
	return core.Refusal(said)
}

// late attend qu'un type créé à l'instant soit connu du cluster.
func (s *session) late(ctx context.Context, d *unstructured.Unstructured) (dynamic.ResourceInterface, error) {
	k := d.GroupVersionKind()
	for {
		if groups, err := restmapper.GetAPIGroupResources(s.disco); err == nil {
			if m, err := restmapper.NewDiscoveryRESTMapper(groups).RESTMapping(k.GroupKind(), k.Version); err == nil {
				if m.Scope.Name() == meta.RESTScopeNameNamespace && d.GetNamespace() == "" {
					d.SetNamespace(metav1.NamespaceDefault)
				}
				return s.door(m.Resource, d.GetNamespace()), nil
			}
		}
		if err := pause(ctx); err != nil {
			return nil, core.Refusal("Kubernetes ne connaît pas encore « " + d.GetKind() + " ». Réessayez dans un instant.")
		}
	}
}

// drop supprime un objet et ceux qu'il a créés.
func (s *session) drop(ctx context.Context, f core.KubeRef) error {
	if f.Resource == "namespaces" && f.Group == "" && system(f.Name) {
		return core.Refusal("Le cluster a besoin de cet espace de noms.")
	}
	defer s.soon()
	policy := metav1.DeletePropagationBackground
	return s.door(gvr(f), f.Space).Delete(ctx, f.Name, metav1.DeleteOptions{PropagationPolicy: &policy})
}
