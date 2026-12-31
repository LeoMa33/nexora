// Package kube lit un cluster Kubernetes. Il n'est utilisé que par l'agent.
package kube

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/gate"
)

const (
	readEvery  = 15 * time.Second
	usageEvery = 5 * time.Second
	calm       = 300 * time.Millisecond // un déploiement produit une rafale de changements
	callLimit  = 15 * time.Second
)

// Reader garde la dernière lecture du cluster relié. L'API de Kubernetes ne
// peut donc jamais ralentir la lecture de Swarm.
type Reader struct {
	dir     string // dossier partagé avec le passage vers le réseau du serveur
	changed func()
	lookup  func(context.Context, []string) (map[string][]string, error)

	mu    sync.Mutex
	link  *session
	last  core.Kube
	usage map[string]core.Usage
}

// session est une liaison, avec tout ce qui s'arrête en même temps qu'elle.
type session struct {
	api     kubernetes.Interface
	meta    metadata.Interface
	stop    context.CancelFunc
	kick    chan struct{}
	loads   map[string]load // par identifiant de service, remplacé à chaque lecture
	pods    map[string]string
	samples map[string]netSample
	near    bool
	nearAt  time.Time
	conf    *rest.Config
	dyn     dynamic.Interface
	disco   discovery.DiscoveryInterface

	guard guard

	npmMu sync.Mutex
	npm   map[types.UID]seenRoutes // redirections lues dans chaque pod de NPM
}

func New(dir string) *Reader { return &Reader{dir: dir, changed: func() {}, last: empty()} }

// OnChange donne la fonction à appeler quand le cluster change.
func (r *Reader) OnChange(f func()) { r.mu.Lock(); defer r.mu.Unlock(); r.changed = f }

func empty() core.Kube {
	return core.Kube{
		Nodes: []core.KubeNode{}, System: []core.KubePart{}, Services: []core.Service{}, Networks: []core.Network{},
		Volumes: []core.Volume{}, Secrets: []core.Sealed{}, Configs: []core.Sealed{}, Links: []core.Link{}, Missed: []core.Link{},
		Doors: []core.KubeDoor{}, Passages: []core.Passage{}, Moves: []core.Move{}, Sites: []core.KubeSpot{}, Routes: []core.Route{}, Directory: []core.LinkSource{},
	}
}

// Snapshot rend la dernière lecture et les mesures.
func (r *Reader) Snapshot() (core.Kube, map[string]core.Usage) {
	_, err := os.Stat(filepath.Join(r.dir, gate.OutReady))
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.last
	out.Gate, out.Linked = err == nil, r.link != nil
	return out, r.usage
}

// Has dit si un service vit dans Kubernetes.
func (r *Reader) Has(id string) bool {
	_, _, err := r.find(id)
	return err == nil
}

func (r *Reader) find(id string) (*session, load, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link == nil {
		return nil, load{}, core.ErrNotFound
	}
	l, ok := r.link.loads[id]
	if !ok {
		return nil, load{}, core.ErrNotFound
	}
	return r.link, l, nil
}

// config décrit la connexion. Elle passe par le fichier socket du passage,
// chiffrée de bout en bout : le passage ne voit que des octets.
func (r *Reader) config(a core.KubeAccess) (*rest.Config, error) {
	host, _, err := net.SplitHostPort(a.Address)
	if err != nil {
		return nil, core.Refusal("L'adresse du cluster ressemble à « 203.0.113.10:6443 ».")
	}
	return &rest.Config{
		Host: "https://" + a.Address, BearerToken: a.Token, UserAgent: "nexora", QPS: 40, Burst: 80, Timeout: 0,
		TLSClientConfig: rest.TLSClientConfig{ServerName: cmp.Or(a.Name, host), CAData: a.CA, CertData: a.Cert, KeyData: a.Key},
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return gate.DialOut(ctx, r.dir, a.Address)
		},
	}, nil
}

// LinkKube essaie un accès, puis suit le cluster. Un accès qui échoue ne
// remplace pas celui en place.
func (r *Reader) LinkKube(ctx context.Context, a core.KubeAccess) error {
	conf, err := r.config(a)
	if err != nil {
		return err
	}
	api, err := kubernetes.NewForConfig(conf)
	if err != nil {
		return core.Refusal("Cet accès est illisible : " + err.Error())
	}
	meta, err := metadata.NewForConfig(conf)
	if err != nil {
		return err
	}
	// Découvrir les types d'objets n'accepte pas de délai par appel : il est ici.
	timed := rest.CopyConfig(conf)
	timed.Timeout = callLimit
	dyn, err := dynamic.NewForConfig(timed)
	if err != nil {
		return err
	}
	disco, err := discovery.NewDiscoveryClientForConfig(timed)
	if err != nil {
		return err
	}
	life, stop := context.WithCancel(context.Background())
	s := &session{conf: conf, dyn: dyn, disco: disco, npm: map[types.UID]seenRoutes{}, api: api, meta: meta, stop: stop, kick: make(chan struct{}, 1), loads: map[string]load{}, pods: map[string]string{}, samples: map[string]netSample{}}
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	first, err := s.read(ctx)
	if err != nil {
		stop()
		return core.Refusal(explain(err))
	}
	r.enforce(ctx, s, &first)
	first.kube.Near = r.near(ctx, s)
	r.mu.Lock()
	if r.link != nil {
		r.link.stop()
	}
	r.link, r.last, r.usage = s, first.kube, nil
	s.loads, s.pods = first.loads, first.pods
	r.mu.Unlock()
	go r.follow(life, s)
	go r.measure(life, s)
	return nil
}

func (r *Reader) UnlinkKube(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link != nil {
		r.link.stop()
	}
	r.link, r.last, r.usage = nil, empty(), nil
	return nil
}

// follow relit le cluster à chaque changement, et de temps en temps au cas où
// un changement serait passé inaperçu.
func (r *Reader) follow(ctx context.Context, s *session) {
	for _, open := range s.watches() {
		go s.watch(ctx, open)
	}
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.kick:
			select {
			case <-ctx.Done():
				return
			case <-time.After(calm):
			}
			select {
			case <-s.kick:
			default:
			}
		}
		call, cancel := context.WithTimeout(ctx, callLimit)
		next, err := s.read(call)
		if err == nil {
			r.enforce(call, s, &next)
			next.kube.Near = r.near(call, s)
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		if err != nil {
			slog.Warn("lire Kubernetes", "erreur", err)
			r.last.Problem = explain(err)
		} else {
			r.last = next.kube
			s.loads, s.pods = next.loads, next.pods
		}
		tell := r.changed
		r.mu.Unlock()
		tell()
	}
}

type opener func(context.Context, metav1.ListOptions) (watch.Interface, error)

func (s *session) watches() []opener {
	all := metav1.NamespaceAll
	return []opener{
		s.api.CoreV1().Pods(all).Watch, s.api.CoreV1().Services(all).Watch, s.api.CoreV1().PersistentVolumeClaims(all).Watch,
		s.api.AppsV1().Deployments(all).Watch, s.api.AppsV1().StatefulSets(all).Watch, s.api.AppsV1().DaemonSets(all).Watch,
		s.api.NetworkingV1().Ingresses(all).Watch, s.api.BatchV1().CronJobs(all).Watch, s.api.BatchV1().Jobs(all).Watch,
	}
}

// watch signale chaque changement d'une famille d'objets, sans en garder le
// contenu : c'est la lecture complète qui fait foi.
func (s *session) watch(ctx context.Context, open opener) {
	for ctx.Err() == nil {
		// Le serveur clôt le suivi après ce délai : un suivi muet et coupé ne dure pas.
		limit := int64(300)
		w, err := open(ctx, metav1.ListOptions{TimeoutSeconds: &limit})
		if err == nil {
			for range w.ResultChan() {
				select {
				case s.kick <- struct{}{}:
				default:
				}
			}
			w.Stop()
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

// explain traduit une panne de l'API en une phrase utile.
func explain(err error) string {
	var said core.Refusal
	var network *url.Error
	switch {
	case errors.As(err, &said):
		return said.Error()
	case apierrors.IsUnauthorized(err):
		return "Le cluster Kubernetes refuse cet accès : il a expiré ou a été retiré."
	case apierrors.IsForbidden(err):
		return "Cet accès n'a pas le droit de lire tout le cluster : " + err.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "Le cluster Kubernetes met trop de temps à répondre."
	case errors.As(err, &network):
		return "Le cluster Kubernetes ne répond pas : " + network.Err.Error()
	}
	return fmt.Sprintf("Le cluster Kubernetes répond par une erreur : %v", err)
}

// PodOwner rend le service d'un pod.
func (r *Reader) PodOwner(uid string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link == nil {
		return ""
	}
	return r.link.pods[uid]
}
