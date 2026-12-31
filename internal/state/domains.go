package state

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// joinWait laisse à Docker le temps de faire entrer un service dans un réseau.
const joinWait = 75 * time.Second

const asleep = core.Refusal("NPM ne tourne pas, ou l'agent de son serveur ne répond pas.")

const askLogin = core.Refusal("Reconnectez Nexora à NPM, son accès a expiré.")

func moving(list []core.Move, id string) bool {
	return slices.ContainsFunc(list, func(m core.Move) bool {
		return slices.ContainsFunc(m.Services, func(x core.MoveService) bool { return x.From == id || x.To == id })
	})
}

// host trouve l'agent du serveur où tourne un service.
func (s *Store) host(id string) (*peer, error) {
	if s.isCompose(id) {
		return s.owner(id)
	}
	view := s.View()
	i := slices.IndexFunc(view.Services, func(x core.Service) bool { return x.ID == id })
	if i < 0 {
		return nil, core.ErrNotFound
	}
	if view.Services[i].Orchestrator == core.KindKubernetes {
		if view.Services[i].Running == 0 {
			return nil, asleep
		}
		return s.gated()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range view.Services[i].Tasks {
		if t.State != "running" {
			continue
		}
		for _, p := range s.peers {
			if p.report != nil && p.report.NodeID == t.NodeID {
				return p, nil
			}
		}
	}
	return nil, asleep
}

// npmToken rend l'accès à un NPM. Pendant un transfert, l'original et la copie
// partagent leurs clés : l'accès de l'un vaut pour l'autre.
func (s *Store) npmToken(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.npm[id] != "" {
		return s.npm[id]
	}
	for _, m := range s.view.Moves {
		for _, x := range m.Services {
			if x.To == id {
				return s.npm[x.From]
			}
			if x.From == id {
				return s.npm[x.To]
			}
		}
	}
	return ""
}
func (s *Store) setToken(id, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" {
		delete(s.npm, id)
	} else {
		s.npm[id] = token
	}
}

// LoginNPM échange le compte de NPM contre un accès d'un jour, gardé en mémoire.
// Le mot de passe n'est pas retenu.
func (s *Store) LoginNPM(ctx context.Context, id string, l core.NPMLogin) (needCode bool, err error) {
	p, err := s.host(id)
	if err != nil {
		return false, err
	}
	a, err := p.LoginNPM(ctx, id, l)
	if err == nil && !a.NeedCode {
		s.setToken(id, a.Token)
	}
	return a.NeedCode, err
}

func (s *Store) LogoutNPM(id string) { s.setToken(id, "") }

// Domains lit les domaines de NPM. connected est faux s'il faut se connecter.
func (s *Store) Domains(ctx context.Context, id string) (out core.Domains, connected bool, err error) {
	token := s.npmToken(id)
	if token == "" {
		return out, false, nil
	}
	p, err := s.host(id)
	if err != nil {
		return out, true, err
	}
	got, err := p.Domains(ctx, id, token)
	if errors.Is(err, core.ErrLogin) {
		s.setToken(id, "")
		return out, false, nil
	}
	if err != nil {
		return out, true, err
	}
	s.mu.Lock()
	if s.npm[id] == token || s.npm[id] == "" && moving(s.view.Moves, id) { // sauf si l'accès a été oublié entre-temps
		s.npm[id] = got.Token
	}
	s.mu.Unlock()
	for i, d := range got.Domains.Domains {
		got.Domains.Domains[i].Service = s.targetOf(id, d.Host)
		if d.Aside != nil {
			got.Domains.Domains[i].Aside.Service = s.targetOf(id, d.Aside.Host)
		}
		for n, x := range d.Paths {
			got.Domains.Domains[i].Paths[n].Service = s.targetOf(id, x.Host)
		}
	}
	for i, x := range got.Streams {
		got.Streams[i].Service = s.targetOf(id, x.Host)
	}
	return got.Domains, true, nil
}

// targetOf reconnaît le service qu'un NPM désigne par ce nom. Un NPM de
// Kubernetes a son propre annuaire.
func (s *Store) targetOf(npm, host string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, _ := s.readKube()
	if k == nil || !slices.ContainsFunc(k.Services, func(x core.Service) bool { return x.ID == npm }) {
		return core.TargetOf(npm, host, s.directory)
	}
	to := core.TargetOf(npm, host, k.Directory)
	id, ok := core.PassageOf(to)
	if !ok {
		return to
	}
	for _, p := range s.view.Passages {
		if p.ID == id {
			return p.To
		}
	}
	return ""
}

// kubeReach trouve sous quel nom un NPM de Kubernetes joint un service, et lui
// ouvre un passage s'il est resté sur Docker.
func (s *Store) kubeReach(ctx context.Context, npm string, to core.Service, port int) (string, int, error) {
	if to.Orchestrator == core.KindKubernetes {
		d, err := s.kubeDoor(ctx, npm, to.ID, port)
		return core.KubeHost(d.Name), d.Port, err
	}
	v := s.View()
	space, _, _ := strings.Cut(s.find(npm).Name, "/")
	for _, p := range v.Passages {
		if p.Space == space && p.To == to.ID && p.Target == port {
			return core.KubeHost(p.Name + "." + p.Space), port, nil
		}
	}
	taken := func(name string) bool {
		return slices.ContainsFunc(v.Passages, func(p core.Passage) bool { return p.Space == space && p.Name == name }) ||
			slices.ContainsFunc(v.Services, func(x core.Service) bool {
				return x.Orchestrator == core.KindKubernetes && x.Name == space+"/"+name
			})
	}
	name := core.KubeSlug(to.ShortName)
	for _, next := range []string{to.Name, to.Name + "-" + strconv.Itoa(port)} {
		if taken(name) {
			name = core.KubeSlug(next)
		}
	}
	err := s.OpenPassage(ctx, core.PassageOrder{From: npm, To: to.ID, Target: port, Name: name})
	return core.KubeHost(name + "." + space), port, err
}

// SaveDomain crée un domaine, ou modifie celui que l'ordre désigne. Sans
// target, un domaine existant garde sa destination.
func (s *Store) SaveDomain(ctx context.Context, id, target string, o core.DomainOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	if o.Token = s.npmToken(id); o.Token == "" {
		return askLogin
	}
	if target == "" {
		if o.ID == 0 {
			return core.Refusal("Choisissez le service à publier.")
		}
		p, err := s.host(id)
		if err != nil {
			return err
		}
		return s.expired(id, p.SaveDomain(ctx, id, o))
	}
	view := s.View()
	i := slices.IndexFunc(view.Services, func(x core.Service) bool { return x.ID == target })
	if i < 0 {
		return core.ErrNotFound
	}
	full := view.Services[i].Name
	inside := s.find(id).Orchestrator == core.KindKubernetes
	if inside || view.Services[i].Orchestrator == core.KindKubernetes {
		p, err := s.host(id)
		if err != nil {
			return err
		}
		if inside {
			o.Host, o.Port, err = s.kubeReach(ctx, id, view.Services[i], o.Port)
		} else {
			var door core.KubeDoor
			door, err = s.kubeDoor(ctx, id, target, o.Port)
			o.Host, o.Port = door.Host, door.Port
		}
		if err != nil {
			return err
		}
		return s.expired(id, p.SaveDomain(ctx, id, o))
	}
	// Le service vient peut-être d'entrer dans le réseau de NPM, ou NPM de
	// redémarrer pour rejoindre le sien.
	for end := time.Now().Add(joinWait); ; {
		s.mu.Lock()
		o.Host = core.HostFor(id, target, full, s.directory)
		s.mu.Unlock()
		err := error(core.Refusal("NPM ne peut pas joindre " + full + ". Reliez-les d'abord par un réseau commun."))
		if o.Host != "" {
			var p *peer
			if p, err = s.host(id); err == nil {
				err = p.SaveDomain(ctx, id, o)
			}
			if err != asleep && err != core.ErrNPMAsleep {
				return s.expired(id, err)
			}
		}
		if time.Now().After(end) {
			return err
		}
		s.refreshSoon()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *Store) SwitchDomain(ctx context.Context, id string, domain int, on bool) error {
	token := s.npmToken(id)
	if token == "" {
		return askLogin
	}
	p, err := s.host(id)
	if err != nil {
		return err
	}
	return s.expired(id, p.SwitchDomain(ctx, id, token, domain, on))
}

func (s *Store) DropDomain(ctx context.Context, id string, domain int) error {
	token := s.npmToken(id)
	if token == "" {
		return askLogin
	}
	p, err := s.host(id)
	if err != nil {
		return err
	}
	return s.expired(id, p.DropDomain(ctx, id, token, domain))
}

func (s *Store) expired(id string, err error) error {
	if errors.Is(err, core.ErrLogin) {
		s.setToken(id, "")
		return askLogin
	}
	return err
}
