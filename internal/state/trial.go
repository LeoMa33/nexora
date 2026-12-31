package state

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	trialEvery = 3 * time.Second
	trialAgain = 15 * time.Second // après un échec
)

// trialOn trouve la nouvelle version à l'essai d'un service.
func trialOn(list []core.Service, id string) (core.Service, bool) {
	i := slices.IndexFunc(list, func(x core.Service) bool { return x.Trial != nil && x.Trial.Of == id })
	if i < 0 {
		return core.Service{}, false
	}
	return list[i], true
}

// gatesOf liste les NPM qui mènent à un service.
func gatesOf(v View, id string) []core.Service {
	out := []core.Service{}
	for _, x := range v.Services {
		if strings.Contains(x.Image, "nginx-proxy-manager") && slices.ContainsFunc(v.Links, func(l core.Link) bool { return l.From == x.ID && l.To == id }) {
			out = append(out, x)
		}
	}
	return out
}

// alone explique pourquoi un service ne peut pas avoir deux versions à la fois.
func alone(v View, x core.Service) string {
	if why := core.TrialRefusal(x); why != "" {
		return why
	}
	if _, busy := trialOn(v.Services, x.ID); busy {
		return "Une nouvelle version de ce service est déjà à l'essai."
	}
	if len(gatesOf(v, x.ID)) == 0 {
		return "Aucun domaine de Nginx Proxy Manager ne mène à ce service : il n'y a pas de visiteurs à partager."
	}
	return ""
}

// guardTrial évite d'arrêter un service vers lequel NPM envoie des visiteurs.
// Supprimer la nouvelle version revient à la retirer proprement.
func (s *Store) guardTrial(ctx context.Context, id string, o core.ServiceOrder) (done bool, err error) {
	x := s.find(id)
	off := o.Action == core.ActionStop || o.Action == core.ActionRemove || o.Action == core.ActionScale && o.Replicas == 0
	switch {
	case !off:
		return false, nil
	case x.Trial != nil && o.Action == core.ActionRemove && s.find(x.Trial.Of).ID != "":
		return true, s.EndTrial(ctx, id, false, nil)
	case x.Trial != nil && x.Trial.Share > 0:
		return false, core.Refusal("Des visiteurs sont sur cette version. Remettez-les d'abord sur l'ancienne.")
	}
	if _, busy := trialOn(s.View().Services, id); busy {
		return false, core.Refusal("Une nouvelle version de ce service est à l'essai. Gardez-la ou retirez-la d'abord.")
	}
	return false, nil
}

// StartTrial lance une nouvelle version à côté d'un service. Les visiteurs
// n'arrivent que plus tard, une fois qu'elle répond.
func (s *Store) StartTrial(ctx context.Context, id string, o core.TrialOrder) (core.Created, error) {
	v := s.View()
	x := s.find(id)
	if x.ID == "" {
		return core.Created{}, core.ErrNotFound
	}
	if why := alone(v, x); why != "" {
		return core.Created{}, core.Refusal(why)
	}
	if x.Image == o.Image {
		return core.Created{}, core.Refusal("Ce service tourne déjà dans cette version.")
	}
	for _, g := range gatesOf(v, id) {
		if s.npmToken(g.ID) == "" {
			return core.Created{}, core.Refusal("Connectez d'abord Nexora à NPM, dans la page Domaines.")
		}
	}
	p, err := s.owner(id)
	if err != nil {
		return core.Created{}, err
	}
	defer s.refreshSoon()
	return p.StartTrial(ctx, id, o)
}

// inner retrouve le port d'un service derrière celui que vise NPM.
func (s *Store) inner(to core.Service, d core.Domain) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if to.Orchestrator != core.KindKubernetes {
		return d.Port
	}
	k, _ := s.readKube()
	if k == nil {
		return d.Port
	}
	for _, x := range k.Doors {
		if x.Service == to.ID && x.Port == d.Port && (x.Host == d.Host || strings.HasPrefix(d.Host+".", x.Name+".")) {
			return x.Target
		}
	}
	return d.Port
}

// reach dit sous quel nom et quel port un NPM joint un service.
func (s *Store) reach(ctx context.Context, npm core.Service, to core.Service, port int) (string, int, error) {
	switch {
	case npm.Orchestrator == core.KindKubernetes:
		return s.kubeReach(ctx, npm.ID, to, port)
	case to.Orchestrator == core.KindKubernetes:
		d, err := s.kubeDoor(ctx, npm.ID, to.ID, port)
		return d.Host, d.Port, err
	}
	s.mu.Lock()
	host := core.HostFor(npm.ID, to.ID, to.Name, s.directory)
	s.mu.Unlock()
	if host == "" {
		return "", 0, core.Refusal("NPM ne peut pas encore joindre " + to.Name + ".")
	}
	return host, port, nil
}

// steer envoie à next cette part des visiteurs de old. Zéro remet tout le monde
// sur old.
func (s *Store) steer(ctx context.Context, old, next core.Service, share int) error {
	changed := 0
	for _, g := range gatesOf(s.View(), old.ID) {
		list, connected, err := s.Domains(ctx, g.ID)
		if err != nil {
			return err
		}
		if !connected {
			return core.Refusal("Reconnectez Nexora à NPM, dans la page Domaines, pour changer la part de visiteurs.")
		}
		p, err := s.host(g.ID)
		if err != nil {
			return err
		}
		for _, d := range list.Domains {
			if d.Service != old.ID {
				continue
			}
			o := core.SplitOrder{ID: d.ID, Token: s.npmToken(g.ID)}
			if o.Share = share; share > 0 {
				if o.Host, o.Port, err = s.reach(ctx, g, next, s.inner(old, d)); err != nil {
					return err
				}
			}
			if err := s.expired(g.ID, p.SplitDomain(ctx, g.ID, o)); err != nil {
				return err
			}
			changed++
		}
	}
	if changed == 0 && share > 0 {
		return core.Refusal("Aucun domaine de NPM ne mène plus à " + old.Name + ".")
	}
	return nil
}

// trial rassemble une nouvelle version et le service qu'elle remplace.
func (s *Store) trial(id string) (old, next core.Service, p *peer, err error) {
	if next = s.find(id); next.Trial == nil {
		return old, next, nil, core.ErrNotFound
	}
	old = s.find(next.Trial.Of)
	p, err = s.owner(id)
	return old, next, p, err
}

// ShareTrial change la part de visiteurs qui reçoit la nouvelle version.
func (s *Store) ShareTrial(ctx context.Context, id string, share int) error {
	s.trials.Lock()
	defer s.trials.Unlock()
	old, next, p, err := s.trial(id)
	if err != nil {
		return err
	}
	switch {
	case old.ID == "":
		return core.Refusal("Le service d'origine n'existe plus.")
	case next.Trial.Step == core.TrialEnding:
		return core.Refusal("La mise à jour se termine déjà.")
	case share > 0 && next.Running == 0:
		return core.Refusal("La nouvelle version ne tourne pas : aucun visiteur ne peut lui être envoyé.")
	}
	defer s.refreshSoon()
	return s.setShare(ctx, p, old, next, share, "")
}

// note garde l'avancement d'un essai. trials doit être pris.
func (s *Store) note(ctx context.Context, p *peer, id string, t core.Trial) error {
	s.noted[id] = time.Now()
	return p.NoteTrial(ctx, id, t)
}

func (s *Store) setShare(ctx context.Context, p *peer, old, next core.Service, share int, halted string) error {
	if err := s.steer(ctx, old, next, share); err != nil {
		return err
	}
	t := *next.Trial
	t.Share, t.Step, t.Halted = share, core.TrialRunning, halted
	return s.note(ctx, p, next.ID, t)
}

// EndTrial garde la nouvelle version, ou la retire. La garder envoie d'abord tout
// le monde dessus, le temps que l'ancien service prenne la même image. La suite
// se fait seule.
func (s *Store) EndTrial(ctx context.Context, id string, keep bool, auth *core.RegistryAuth) error {
	s.trials.Lock()
	defer s.trials.Unlock()
	old, next, p, err := s.trial(id)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	if !keep {
		if old.ID != "" {
			if err := s.steer(ctx, old, next, 0); err != nil {
				return err
			}
		}
		return s.dropTrial(ctx, p, next)
	}
	if old.ID == "" {
		return core.Refusal("Le service d'origine n'existe plus.")
	}
	if next.Running == 0 {
		return core.Refusal("La nouvelle version ne tourne pas.")
	}
	d, err := p.Draft(ctx, old.ID)
	if err != nil {
		return err
	}
	if err := s.setShare(ctx, p, old, next, 100, ""); err != nil {
		return err
	}
	d.Image = next.Image
	if err := p.UpdateService(ctx, old.ID, core.DraftOrder{Draft: d, Auth: auth}); err != nil {
		return err
	}
	t := *next.Trial
	t.Share, t.Step, t.Halted = 100, core.TrialEnding, ""
	return s.note(ctx, p, id, t)
}

// dropTrial retire la nouvelle version, et l'adresse ouverte pour elle.
func (s *Store) dropTrial(ctx context.Context, p *peer, next core.Service) error {
	for _, x := range s.View().Passages {
		if x.To == next.ID {
			if err := s.DropPassage(ctx, x.ID); err != nil && !errors.Is(err, core.ErrNotFound) {
				return err
			}
		}
	}
	if err := p.RunService(ctx, next.ID, core.ServiceOrder{Action: core.ActionRemove, Purge: true}); err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	return nil
}

// watchTrials fait avancer les essais : premiers visiteurs, retour si la
// nouvelle version va mal, puis ménage à la fin.
func (s *Store) watchTrials(ctx context.Context) {
	wait := map[string]time.Time{}
	tick := time.NewTicker(trialEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, x := range s.View().Services {
			if x.Trial == nil || time.Now().Before(wait[x.ID]) {
				continue
			}
			step, cancel := context.WithTimeout(ctx, time.Minute)
			err := s.stepTrial(step, x.ID)
			cancel()
			s.noteProblem(x.ID, err)
			delete(wait, x.ID)
			if err != nil {
				wait[x.ID] = time.Now().Add(trialAgain)
			}
		}
	}
}

func (s *Store) noteProblem(id string, err error) {
	text := ""
	var refusal core.Refusal
	switch {
	case errors.As(err, &refusal):
		text = refusal.Error()
	case err != nil && !errors.Is(err, core.ErrNotFound):
		slog.Warn("mise à jour à deux versions", "service", id, "erreur", err)
		text = "Nexora n'a pas pu avancer. Le détail est dans ses logs, un nouvel essai suit."
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stuck[id] == text {
		return
	}
	if text == "" {
		delete(s.stuck, id)
	} else {
		s.stuck[id] = text
	}
	go s.refreshSoon()
}

func (s *Store) stepTrial(ctx context.Context, id string) error {
	s.trials.Lock()
	defer s.trials.Unlock()
	// La vue a un instant de retard sur le dernier changement.
	if time.Since(s.noted[id]) < 2*trialEvery {
		return nil
	}
	old, next, p, err := s.trial(id)
	if err != nil {
		delete(s.noted, id)
		return err
	}
	if old.ID == "" {
		if s.View().Online {
			return core.Refusal("Le service d'origine n'existe plus. Retirez cette version, ou gardez-la telle quelle.")
		}
		return nil
	}
	t := next.Trial
	ready := next.State == core.StateOK && next.Desired > 0 && next.Running >= next.Desired
	switch t.Step {
	case core.TrialStarting:
		if !ready {
			return nil
		}
		defer s.refreshSoon()
		share := 0
		if t.Mode == core.TrialCanary {
			share = core.FirstShare
		}
		return s.setShare(ctx, p, old, next, share, "")
	case core.TrialRunning:
		if !t.Auto || t.Share == 0 {
			return nil
		}
		if slices.ContainsFunc(gatesOf(s.View(), old.ID), func(g core.Service) bool { return s.npmToken(g.ID) == "" }) {
			return core.Refusal("Nexora n'est plus connecté à NPM : il ne peut pas remettre seul les visiteurs sur l'ancienne version. Reconnectez-le dans la page Domaines.")
		}
		why := ""
		if next.Running == 0 {
			why = "elle ne tournait plus"
		} else if n, bad := s.book.Health(id, time.Now().Add(-core.BadAfter)); n >= core.BadCount && float64(bad) > float64(n)*core.BadShare {
			// Si l'ancienne va aussi mal, la nouvelle n'y est pour rien.
			if m, worse := s.book.Health(old.ID, time.Now().Add(-core.BadAfter)); m < core.BadCount || float64(bad)/float64(n) > 2*float64(worse)/float64(m) {
				why = "trop de ses réponses étaient des erreurs"
			}
		}
		if why == "" {
			return nil
		}
		defer s.refreshSoon()
		return s.setShare(ctx, p, old, next, 0, why)
	case core.TrialEnding:
		if old.State == core.StateUpdating || old.State == core.StateStarting {
			return nil
		}
		if old.Image != next.Image || old.Undone {
			back := *t
			back.Step, back.Halted = core.TrialRunning, "l'ancien service n'a pas réussi à démarrer avec cette version. Les visiteurs restent sur la nouvelle"
			defer s.refreshSoon()
			return s.note(ctx, p, id, back)
		}
		if old.State != core.StateOK || old.Running < old.Desired {
			return nil
		}
		defer s.refreshSoon()
		if err := s.steer(ctx, old, next, 0); err != nil {
			return err
		}
		return s.dropTrial(ctx, p, next)
	}
	return nil
}
