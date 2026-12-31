package kube

import (
	"context"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/gate"
)

const (
	markOwner   = "app.kubernetes.io/managed-by"
	markPassage = "nexora.io/passage" // port du relais sur le serveur
	markService = "nexora.io/service"
	markKind    = "nexora.io/orchestrateur"
	markTarget  = "nexora.io/port"
	markFrom    = "nexora.io/pour"

	nearEvery = time.Minute
)

// passages lit les noms que Nexora a donnés dans Kubernetes à des services de
// Docker. Ces objets font foi : Nexora n'en garde pas de liste.
func passages(services []corev1.Service) []core.Passage {
	out := []core.Passage{}
	for _, s := range services {
		port, err := strconv.Atoi(s.Annotations[markPassage])
		if err != nil || len(s.Spec.Selector) > 0 {
			continue
		}
		target, _ := strconv.Atoi(s.Annotations[markTarget])
		out = append(out, core.Passage{
			ID: place(s.Namespace, s.Name), Space: s.Namespace, Name: s.Name, From: s.Annotations[markFrom],
			Service: s.Annotations[markService], Compose: s.Annotations[markKind] == string(core.KindCompose), Target: target, Port: port,
		})
	}
	return out
}

// address dit sous quels noms un service se joint depuis son espace, et depuis
// tout le cluster.
func address(s corev1.Service) (short string, full []string) {
	for _, form := range []string{"", ".svc", ".svc.cluster.local"} {
		full = append(full, s.Name+"."+s.Namespace+form)
	}
	if fixed(s) {
		full = append(full, s.Spec.ClusterIP)
	}
	return s.Name, full
}

func fixed(s corev1.Service) bool {
	return s.Spec.ClusterIP != "" && s.Spec.ClusterIP != corev1.ClusterIPNone
}

func doorsOf(id string, l load, s corev1.Service) []core.KubeDoor {
	out := []core.KubeDoor{}
	for _, p := range s.Spec.Ports {
		if fixed(s) && (p.Protocol == corev1.ProtocolTCP || p.Protocol == "") {
			out = append(out, core.KubeDoor{Service: id, Name: s.Name + "." + s.Namespace, Host: s.Spec.ClusterIP, Port: int(p.Port), Target: targetOf(l, p),
				Public: s.Spec.Type == corev1.ServiceTypeLoadBalancer})
		}
	}
	return out
}

// targetOf traduit un port donné par son nom.
func targetOf(l load, p corev1.ServicePort) int {
	if n := p.TargetPort.IntValue(); n > 0 {
		return n
	}
	for _, c := range l.template.Spec.Containers {
		for _, x := range c.Ports {
			if x.Name != "" && x.Name == p.TargetPort.StrVal {
				return int(x.ContainerPort)
			}
		}
	}
	return int(p.Port)
}

// near vérifie, depuis le serveur, qu'une adresse de service du cluster répond.
// Un cluster installé ailleurs n'y répond pas.
func (r *Reader) near(ctx context.Context, s *session) bool {
	if time.Since(s.nearAt) < nearEvery {
		return s.near
	}
	api, err := s.api.CoreV1().Services(metav1.NamespaceDefault).Get(ctx, "kubernetes", metav1.GetOptions{})
	if err != nil || !fixed(*api) {
		return false
	}
	c, err := gate.DialOut(ctx, r.dir, net.JoinHostPort(api.Spec.ClusterIP, "443"))
	if err == nil {
		c.Close()
	}
	s.nearAt, s.near = time.Now(), err == nil
	return s.near
}

// AddDoor donne une adresse fixe à un service qui n'en a pas sur ce port.
func (r *Reader) AddDoor(ctx context.Context, o core.DoorOrder) (core.KubeDoor, error) {
	var none core.KubeDoor
	s, l, err := r.find(o.Service)
	if err != nil {
		return none, err
	}
	pick, err := labels.ConvertSelectorToLabelsMap(l.selector)
	if err != nil || len(pick) == 0 {
		pick = l.template.Labels
	}
	if len(pick) == 0 {
		return none, core.Refusal(place(l.ns, l.name) + " ne porte aucune étiquette : Kubernetes ne saurait pas lui envoyer de trafic.")
	}
	api := s.api.CoreV1().Services(l.ns)
	name := strings.ReplaceAll(l.name, ".", "-")
	for _, try := range []string{name, name + "-" + strconv.Itoa(o.Port)} {
		made, err := api.Create(ctx, &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: try, Namespace: l.ns, Labels: map[string]string{markOwner: manager}},
			Spec:       corev1.ServiceSpec{Selector: pick, Ports: []corev1.ServicePort{{Port: int32(o.Port), Protocol: corev1.ProtocolTCP}}},
		}, metav1.CreateOptions{FieldManager: manager})
		if apierrors.IsAlreadyExists(err) {
			// La même adresse vient peut-être d'être créée.
			old, gerr := api.Get(ctx, try, metav1.GetOptions{})
			if gerr != nil || !maps.Equal(old.Spec.Selector, pick) || !fixed(*old) || !slices.ContainsFunc(old.Spec.Ports, func(p corev1.ServicePort) bool { return int(p.Port) == o.Port }) {
				continue
			}
			return doorsOf(o.Service, l, corev1.Service{ObjectMeta: old.ObjectMeta, Spec: corev1.ServiceSpec{ClusterIP: old.Spec.ClusterIP, Type: old.Spec.Type,
				Ports: slices.DeleteFunc(old.Spec.Ports, func(p corev1.ServicePort) bool { return int(p.Port) != o.Port })}})[0], nil
		}
		if err != nil {
			return none, refusalOf(err)
		}
		s.soon()
		return doorsOf(o.Service, l, *made)[0], nil
	}
	return none, core.Refusal("Les noms possibles pour cette adresse sont déjà pris dans l'espace " + l.ns + ".")
}

// AddPassage donne à un service de Docker un nom dans l'espace de l'appelant.
func (r *Reader) AddPassage(ctx context.Context, p core.PassageSpec) error {
	s, l, err := r.find(p.Order.From)
	if err != nil {
		return err
	}
	defer s.soon()
	return s.passage(ctx, l.ns, p)
}

func (s *session) passage(ctx context.Context, ns string, p core.PassageSpec) error {
	kind := core.KindSwarm
	if p.Relay.Compose {
		kind = core.KindCompose
	}
	meta := metav1.ObjectMeta{Name: p.Order.Name, Namespace: ns, Labels: map[string]string{markOwner: manager}, Annotations: map[string]string{
		markPassage: strconv.Itoa(p.Relay.Port), markService: p.Relay.Service, markKind: string(kind),
		markTarget: strconv.Itoa(p.Order.Target), markFrom: p.Order.From,
	}}
	made, err := s.api.CoreV1().Services(ns).Create(ctx, &corev1.Service{
		ObjectMeta: meta, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: int32(p.Order.Target), Protocol: corev1.ProtocolTCP}}},
	}, metav1.CreateOptions{FieldManager: manager})
	if apierrors.IsAlreadyExists(err) {
		return core.Refusal("Le nom « " + p.Order.Name + " » est déjà pris dans l'espace " + ns + ". Choisissez-en un autre.")
	}
	if err != nil {
		return refusalOf(err)
	}
	// La cible appartient au service : elle part avec lui.
	owner := metav1.OwnerReference{APIVersion: "v1", Kind: "Service", Name: made.Name, UID: made.UID}
	port, protocol, name := int32(p.Relay.Port), corev1.ProtocolTCP, ""
	tags := maps.Clone(meta.Labels)
	tags[discoveryv1.LabelServiceName] = made.Name
	tags[discoveryv1.LabelManagedBy] = manager
	_, err = s.api.DiscoveryV1().EndpointSlices(ns).Create(ctx, &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: made.Name + "-nexora", Namespace: ns, Labels: tags, OwnerReferences: []metav1.OwnerReference{owner}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{p.Relay.Address}}},
		Ports:       []discoveryv1.EndpointPort{{Name: &name, Port: &port, Protocol: &protocol}},
	}, metav1.CreateOptions{FieldManager: manager})
	if err != nil {
		if derr := s.api.CoreV1().Services(ns).Delete(context.WithoutCancel(ctx), made.Name, metav1.DeleteOptions{}); derr != nil {
			return refusalOf(derr)
		}
		return refusalOf(err)
	}
	return nil
}

// DropPassage retire un nom donné par Nexora, et lui seul.
func (r *Reader) DropPassage(ctx context.Context, id string) error {
	r.mu.Lock()
	s := r.link
	known := slices.ContainsFunc(r.last.Passages, func(p core.Passage) bool { return p.ID == id })
	r.mu.Unlock()
	if s == nil || !known {
		return core.ErrNotFound
	}
	ns, name, _ := strings.Cut(id, "/")
	defer s.soon()
	return refusalOf(s.api.CoreV1().Services(ns).Delete(ctx, name, metav1.DeleteOptions{}))
}
