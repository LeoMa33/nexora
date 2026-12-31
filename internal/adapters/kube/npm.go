package kube

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/npm"
)

const (
	routesEvery = 15 * time.Second
	routesWait  = 4 * time.Second
)

type seenRoutes struct {
	at     time.Time
	routes []core.Route
}

func isNPM(image string) bool { return strings.Contains(image, "nginx-proxy-manager") }

func (s *session) npmIn(ns, pod, container, token string) npm.API {
	return npm.API{Token: token, Run: func(ctx context.Context, script string, line []byte) ([]byte, error) {
		return s.run(ctx, ns, pod, container, []string{"node", "-e", script}, line, npm.Limit)
	}}
}

// routes lit les redirections des NPM du cluster, sans les relire à chaque fois.
func (s *session) routes(ctx context.Context, pods []corev1.Pod) map[types.UID][]core.Route {
	out, seen := map[types.UID][]core.Route{}, map[types.UID]seenRoutes{}
	if s.conf == nil {
		return out
	}
	s.npmMu.Lock()
	defer s.npmMu.Unlock()
	for _, p := range pods {
		i := slices.IndexFunc(p.Spec.Containers, func(c corev1.Container) bool { return isNPM(c.Image) })
		if i < 0 || system(p.Namespace) || !runs(p, p.Spec.Containers[i].Name) {
			continue
		}
		last := s.npm[p.UID]
		if time.Since(last.at) > routesEvery {
			call, cancel := context.WithTimeout(ctx, routesWait)
			routes, err := s.npmIn(p.Namespace, p.Name, p.Spec.Containers[i].Name, "").Routes(call)
			cancel()
			if err != nil {
				slog.Warn("lire les redirections de NPM", "pod", p.Name, "erreur", err)
				routes = last.routes
			}
			last = seenRoutes{time.Now(), routes}
		}
		out[p.UID], seen[p.UID] = last.routes, last
	}
	s.npm = seen
	return out
}

func (r *Reader) npmOf(ctx context.Context, service, token string) (*session, npm.API, error) {
	s, l, err := r.find(service)
	if err != nil {
		return nil, npm.API{}, err
	}
	p, container, ok, err := s.alive(ctx, l)
	if err != nil {
		return nil, npm.API{}, err
	}
	if !ok || !isNPM(mainContainer(l.template).Image) {
		return nil, npm.API{}, core.Refusal("Aucun Nginx Proxy Manager ne tourne pour ce service.")
	}
	return s, s.npmIn(l.ns, p.Name, container, token), nil
}

func (r *Reader) LoginNPM(ctx context.Context, service string, l core.NPMLogin) (core.NPMAccess, error) {
	_, a, err := r.npmOf(ctx, service, "")
	if err != nil {
		return core.NPMAccess{}, err
	}
	return a.Login(ctx, l)
}

func (r *Reader) Domains(ctx context.Context, service, token string) (core.NPMState, error) {
	_, a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return core.NPMState{}, err
	}
	return a.Domains(ctx)
}

// tune modifie NPM, puis fait relire ses redirections.
func (r *Reader) tune(ctx context.Context, service, token string, change func(npm.API) error) error {
	s, a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return err
	}
	defer s.reroute()
	return change(a)
}

func (s *session) reroute() {
	s.npmMu.Lock()
	clear(s.npm)
	s.npmMu.Unlock()
	s.soon()
}

func (r *Reader) SaveDomain(ctx context.Context, service string, o core.DomainOrder) error {
	return r.tune(ctx, service, o.Token, func(a npm.API) error { return a.Save(ctx, o) })
}

func (r *Reader) SwitchDomain(ctx context.Context, service, token string, id int, on bool) error {
	return r.tune(ctx, service, token, func(a npm.API) error { return a.Switch(ctx, id, on) })
}

func (r *Reader) DropDomain(ctx context.Context, service, token string, id int) error {
	return r.tune(ctx, service, token, func(a npm.API) error { return a.Drop(ctx, id) })
}

func (r *Reader) SplitDomain(ctx context.Context, service string, o core.SplitOrder) error {
	return r.tune(ctx, service, o.Token, func(a npm.API) error { return a.Split(ctx, o) })
}
