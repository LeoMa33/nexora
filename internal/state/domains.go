package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// joinWait laisse à Docker le temps de faire entrer un service dans un réseau.
const joinWait = 75 * time.Second

const asleep = core.Refusal("NPM ne tourne pas, ou l'agent de son serveur ne répond pas.")

const askLogin = core.Refusal("Reconnectez Nexora à NPM, son accès a expiré.")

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

func (s *Store) npmToken(id string) string { s.mu.Lock(); defer s.mu.Unlock(); return s.npm[id] }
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
	directory := s.directory
	if s.npm[id] == token { // sauf si l'accès a été oublié entre-temps
		s.npm[id] = got.Token
	}
	s.mu.Unlock()
	for i, d := range got.Domains.Domains {
		got.Domains.Domains[i].Service = core.TargetOf(id, d.Host, directory)
	}
	return got.Domains, true, nil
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
	if view.Services[i].Orchestrator == core.KindKubernetes {
		door, err := s.kubeDoor(ctx, id, target, o.Port)
		if err != nil {
			return err
		}
		p, err := s.host(id)
		if err != nil {
			return err
		}
		o.Host, o.Port = door.Host, door.Port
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
