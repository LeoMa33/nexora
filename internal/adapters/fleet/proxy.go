package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/npm"
)

const (
	npmOnce  = 90 * time.Second // un essai, avec un rechargement de nginx par domaine
	npmWait  = 4 * time.Minute  // premier démarrage de NPM, migrations comprises
	siteWait = 20 * time.Second // un site met parfois du temps à répondre à la copie
)

// sitesOf prépare le contrôle des sites, en gardant ce que l'essai a montré.
func sitesOf(list []core.MoveProxy, old []core.MovedSite) []core.MovedSite {
	out := []core.MovedSite{}
	for _, p := range list {
		for _, s := range p.Sites {
			x := core.MovedSite{Proxy: p.Service, Site: s, Before: -1, After: -1}
			if i := slices.IndexFunc(old, func(o core.MovedSite) bool { return o.Proxy == p.Service && o.Site == s }); i >= 0 {
				x = old[i]
			}
			out = append(out, x)
		}
	}
	return out
}

// catchUp prévoit une adresse pour les cibles ajoutées dans NPM depuis la copie.
func (j *job) catchUp(ctx context.Context, list []core.MoveProxy) error {
	j.proxies = list
	if len(list) == 0 {
		return nil
	}
	t := transfer{order: core.MoveOrder{Space: j.m.Space}}
	moved := map[string]string{}
	for _, s := range j.m.Services {
		moved[s.From] = s.As
	}
	for _, p := range list {
		for _, x := range p.Turns {
			if slices.ContainsFunc(j.m.Turns, func(o core.MovedTurn) bool { return o.Proxy == p.Service && o.Host == x.Host && o.Port == x.Port }) {
				continue
			}
			if moved[x.Service] != "" && x.Service != p.Service {
				return core.Refusal(fmt.Sprintf("NPM appelle maintenant %s sur le port %d, inconnu de la copie. Retirez la copie, puis recommencez.", x.Name, x.Port))
			}
			turn := t.aim(p.Service, x, moved)
			if x.Service != p.Service {
				c := &t.calls[len(t.calls)-1]
				if slices.ContainsFunc(j.m.Passages, func(o core.MovePassage) bool { return o.ID == j.m.Space+"/"+c.name }) {
					c.name = core.KubeSlug(fmt.Sprintf("%s-%d", x.Name, x.Port))
					turn.To = core.KubeHost(c.name + "." + j.m.Space)
				}
				if err := j.passage(ctx, *c); err != nil {
					return err
				}
				t.calls = t.calls[:len(t.calls)-1]
			}
			j.m.Turns = append(j.m.Turns, turn)
		}
	}
	return j.save(ctx, j.m.State)
}

// patient réessaie tant que NPM démarre.
func patient(ctx context.Context, do func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, npmWait)
	defer cancel()
	seen := ""
	for {
		try, stop := context.WithTimeout(ctx, npmOnce)
		err := do(try)
		stop()
		if err != nil && err.Error() != seen {
			seen = err.Error()
			slog.Info("NPM n'est pas encore prêt", "raison", err)
		}
		var said core.Refusal
		if err == nil || errors.Is(err, core.ErrLogin) || errors.As(err, &said) && !errors.Is(err, core.ErrNPMAsleep) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(2 * time.Second):
		}
	}
}

func (j *job) eachProxy(tried bool, do func(p core.MoveProxy, s core.MoveService) error) error {
	for _, p := range j.proxies {
		for _, s := range j.m.Services {
			if s.From == p.Service && (s.Try || !tried) && s.Replicas > 0 {
				if err := do(p, s); err != nil {
					return core.Refusal(s.Name + " : " + err.Error())
				}
			}
		}
	}
	return nil
}

func (j *job) turnsOf(proxy string) []core.Turn {
	out := []core.Turn{}
	for _, x := range j.m.Turns {
		if x.Proxy == proxy {
			out = append(out, x.Turn)
		}
	}
	return out
}

// retarget corrige les cibles dans la copie de NPM. L'original n'est pas touché.
func (j *job) retarget(ctx context.Context, tried bool) error {
	return j.eachProxy(tried, func(p core.MoveProxy, s core.MoveService) error {
		j.show("Correction des cibles dans la copie de "+s.Name, 0)
		defer j.b.Reroute()
		return patient(ctx, func(ctx context.Context) error {
			a, err := j.b.NPM(ctx, s.As, p.Token)
			if err != nil {
				return err
			}
			return a.Retarget(ctx, j.turnsOf(p.Service))
		})
	})
}

// restore remet les anciennes cibles dans les données ramenées de Kubernetes.
func (j *job) restore(ctx context.Context) error {
	return j.eachProxy(false, func(p core.MoveProxy, s core.MoveService) error {
		j.show("Retour aux anciennes cibles dans "+s.Name, 0)
		old := slices.Clone(p.Back)
		for _, x := range j.turnsOf(p.Service) {
			if x.To != "127.0.0.1" { // vaut aussi pour l'original
				old = append(old, core.Turn{Host: x.To, Port: x.ToPort, To: x.Host, ToPort: x.Port})
			}
		}
		return patient(ctx, func(ctx context.Context) error {
			a, err := j.f.Reader.NPM(ctx, p.Service, p.Token)
			if err != nil {
				return core.ErrNPMAsleep // il vient d'être relancé
			}
			return a.Retarget(ctx, old)
		})
	})
}

// before note ce que chaque site répond aujourd'hui. Sans réponse, il ne
// comptera pas : la copie n'est pas tenue de faire mieux.
func (j *job) before(ctx context.Context) {
	if len(j.proxies) == 0 {
		return
	}
	j.m.Sites = sitesOf(j.proxies, j.m.Sites)
	j.show("Contrôle des sites avant la bascule", 0)
	err := j.eachProxy(false, func(p core.MoveProxy, _ core.MoveService) error {
		a, err := j.f.Reader.NPM(ctx, p.Service, p.Token)
		if err != nil {
			return err
		}
		return j.probe(ctx, a, p.Service, func(s *core.MovedSite, code int) { s.Before = code })
	})
	if err != nil {
		slog.Warn("contrôler les sites de NPM", "erreur", err)
	}
}

func (j *job) probe(ctx context.Context, a npm.API, proxy string, set func(*core.MovedSite, int)) error {
	sites, at := []core.Site{}, []int{}
	for i, s := range j.m.Sites {
		if s.Proxy == proxy {
			sites, at = append(sites, s.Site), append(at, i)
		}
	}
	codes, err := a.Probe(ctx, sites)
	if err != nil {
		return err
	}
	for n, i := range at {
		if n < len(codes) {
			set(&j.m.Sites[i], codes[n])
		}
	}
	return nil
}

// check demande chaque site à la copie. À la bascule, un site perdu qui marchait
// encore pendant l'essai suffit à revenir à Swarm.
func (j *job) check(ctx context.Context, trial bool) error {
	if len(j.proxies) == 0 {
		return nil
	}
	if trial {
		j.before(ctx)
	}
	known := slices.Clone(j.m.Sites)
	lost := func() []string {
		out := []string{}
		for i, s := range j.m.Sites {
			if s.Before >= 0 && s.Lost() && (trial || !known[i].Lost()) {
				out = append(out, s.Name+s.Path)
			}
		}
		return out
	}
	err := j.eachProxy(trial, func(p core.MoveProxy, s core.MoveService) error {
		j.show("Contrôle des sites par la copie de "+s.Name, 0)
		for end := time.Now().Add(siteWait); ; {
			a, err := j.b.NPM(ctx, s.As, p.Token)
			if err == nil {
				err = j.probe(ctx, a, p.Service, func(x *core.MovedSite, code int) { x.After = code })
			}
			if err == nil && len(lost()) == 0 || time.Now().After(end) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	})
	if list := lost(); err == nil && !trial && len(list) > 0 {
		return core.Refusal("Ces sites ne répondent plus par Kubernetes : " + strings.Join(list, ", ") + ".")
	}
	if trial && err != nil {
		slog.Warn("contrôler les sites de la copie", "erreur", err)
		return nil
	}
	return err
}

// sweep retire les passages que plus personne n'emprunte.
func (j *job) sweep(ctx context.Context, list []core.MovePassage) {
	for _, p := range list {
		k, _ := j.f.kube.Snapshot()
		err := j.f.kube.DropPassage(ctx, p.ID)
		if err == nil && !slices.ContainsFunc(k.Passages, func(x core.Passage) bool { return x.ID != p.ID && x.Port == p.Port }) {
			err = j.f.Reader.CloseLocal(ctx, p.Port)
		}
		if err != nil && !errors.Is(err, core.ErrNotFound) {
			slog.Warn("retirer un passage inutile", "passage", p.ID, "erreur", err)
		}
	}
}
