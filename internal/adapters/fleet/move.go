package fleet

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/adapters/kube"
	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/core"
)

var _ core.Mover = (*Fleet)(nil)

const errMoving = core.Refusal("Un autre passage est en cours. Attendez qu'il se termine.")

// mover suit le seul passage qui travaille. Les autres attendent une décision.
type mover struct {
	mu   sync.Mutex
	now  *core.Move
	stop context.CancelFunc
	wait sync.WaitGroup
	at   time.Time // dernier avancement annoncé
}

// overlay remplace, dans la lecture du cluster, le passage en plein travail.
func (f *Fleet) overlay(k *core.Kube) {
	f.moves.mu.Lock()
	defer f.moves.mu.Unlock()
	k.Moves = slices.Clone(k.Moves)
	if f.lost != nil {
		k.Moves = append(k.Moves, *f.lost)
	}
	now := f.moves.now
	if now == nil {
		return
	}
	if i := slices.IndexFunc(k.Moves, func(m core.Move) bool { return m.ID == now.ID }); i >= 0 {
		k.Moves[i] = *now
	} else {
		k.Moves = append(k.Moves, *now)
	}
}

// ring prévient les écrans.
func (f *Fleet) ring() { f.moves.mu.Lock(); tell := f.tell; f.moves.mu.Unlock(); tell() }

// job est un passage au travail.
type job struct {
	f *Fleet
	b *kube.Bench
	m core.Move
	// silent sert à un import : ce n'est pas un passage, il ne se montre pas.
	silent bool
	// proxies porte les accès aux NPM déplacés. Ils ne sont jamais enregistrés.
	proxies []core.MoveProxy
}

// show annonce l'avancement aux écrans, sans les inonder.
func (j *job) show(step string, percent int) {
	if j.silent {
		return
	}
	mv := &j.f.moves
	mv.mu.Lock()
	quiet := j.m.Step == step && time.Since(mv.at) < time.Second
	j.m.Busy, j.m.Step, j.m.Percent = true, step, percent
	mv.now = snapshot(j.m)
	if !quiet {
		mv.at = time.Now()
	}
	mv.mu.Unlock()
	if !quiet {
		j.f.ring()
	}
}

// snapshot copie ce que le travail continue de modifier.
func snapshot(m core.Move) *core.Move {
	m.Services, m.Domains, m.Passages = slices.Clone(m.Services), slices.Clone(m.Domains), slices.Clone(m.Passages)
	m.Turns, m.Sites = slices.Clone(m.Turns), slices.Clone(m.Sites)
	return &m
}

func (j *job) save(ctx context.Context, state core.MoveState) error {
	if j.silent {
		return nil
	}
	j.m.State = state // le reste de l'écran suit au prochain avancement
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	return j.b.Save(ctx, j.m)
}

// work lance un travail long et rend la main. begin est fait avant de répondre :
// son refus arrive tout de suite à l'écran.
func (f *Fleet) work(m core.Move, begin, run func(ctx context.Context, j *job) error) error {
	b, err := f.kube.Bench(m.Space, m.ID)
	if err != nil {
		return err
	}
	mv := &f.moves
	mv.mu.Lock()
	if mv.now != nil {
		mv.mu.Unlock()
		return errMoving
	}
	m.Busy = true
	mv.now = snapshot(m)
	f.lost = nil
	ctx, stop := context.WithTimeout(context.Background(), 12*time.Hour)
	mv.stop = stop
	mv.mu.Unlock()
	j := &job{f: f, b: b, m: m}
	end := func() {
		stop()
		mv.mu.Lock()
		mv.now = nil
		mv.mu.Unlock()
		f.ring()
	}
	if err := begin(ctx, j); err != nil {
		end()
		return err
	}
	mv.wait.Go(func() {
		defer end()
		if err := run(ctx, j); err != nil {
			slog.Error("passage vers Kubernetes", "espace", m.Space, "erreur", err)
		}
		// Laisser la lecture suivante voir l'état enregistré avant de retirer celui-ci.
		time.Sleep(2 * time.Second)
	})
	return nil
}

// StartMove copie les services dans Kubernetes. Les originaux continuent de
// tourner : seule leur écriture est suspendue quelques secondes, le temps de
// copier leurs derniers changements.
func (f *Fleet) StartMove(ctx context.Context, o core.MoveOrder) error {
	if o.To == core.KindSwarm {
		return f.Reader.Raise(ctx, o)
	}
	t, err := f.prepare(ctx, o)
	switch {
	case err != nil:
		return err
	case len(t.plan.Refused) > 0:
		return core.Refusal(strings.Join(t.plan.Refused, " "))
	case o.Print != t.plan.Print:
		return core.Refusal("Quelque chose a changé depuis l'aperçu. Vérifiez-le de nouveau avant de confirmer.")
	}
	m := core.Move{ID: strconv.FormatInt(time.Now().UnixMilli(), 36), Space: o.Space, Source: o.From, Target: core.KindKubernetes, State: core.MoveCopying, At: time.Now(),
		Services: []core.MoveService{}, Volumes: t.plan.Volumes, Passages: []core.MovePassage{}, Domains: []core.MovedDomain{}, Turns: t.plan.Turns, Networks: []string{}, Sites: sitesOf(o.Proxies, nil)}
	for _, p := range t.parts {
		m.Services = append(m.Services, core.MoveService{From: p.from.ID, Name: p.from.Name, As: p.draft.Name, Replicas: p.from.Replicas,
			Global: p.from.Global, Try: slices.Contains(o.Try, p.from.ID), Published: append([]core.DraftPort{}, p.from.Published...), Print: p.from.Print, Restart: p.from.Restart, Locals: []core.MoveLocal{}})
	}
	return f.work(m, func(ctx context.Context, j *job) error {
		fresh, err := j.b.Open(ctx)
		if err != nil {
			return err
		}
		j.m.Fresh, j.proxies = fresh, o.Proxies
		return j.save(ctx, core.MoveCopying)
	}, func(ctx context.Context, j *job) error {
		err := j.copy(ctx, t)
		if err == nil {
			return j.save(ctx, core.MoveTrial)
		}
		// Une copie à moitié faite ne sert à rien : elle est retirée, avec sa raison
		// gardée à l'écran.
		reason := err.Error()
		if cerr := j.clear(context.WithoutCancel(ctx)); cerr != nil {
			slog.Error("retirer une copie inachevée", "erreur", cerr)
		}
		f.failed(j.m, reason)
		return err
	})
}

// failed garde un échec dont il ne reste rien dans le cluster, jusqu'au
// prochain passage ou jusqu'à ce qu'on le ferme.
func (f *Fleet) failed(m core.Move, reason string) {
	f.moves.mu.Lock()
	defer f.moves.mu.Unlock()
	m.Problem, m.Busy, m.State = reason, false, core.MoveEnding
	f.lost = snapshot(m)
}

func (j *job) copy(ctx context.Context, t transfer) error {
	j.show("Copie des secrets et des fichiers", 0)
	ids := []string{}
	for _, s := range t.secrets {
		ids = append(ids, s.id)
	}
	values, err := j.f.Reader.Reveal(ctx, ids)
	if err != nil {
		return err
	}
	if err := j.lay(ctx, t, values, func(ctx context.Context, name string, size int64) error {
		_, err := j.b.Claim(ctx, name, size)
		return err
	}); err != nil {
		return err
	}
	if err := j.haul(ctx, true, false); err != nil {
		return err
	}
	return j.try(ctx)
}

// lay crée dans l'espace tout ce dont les services ont besoin, puis les services
// eux-mêmes, à l'arrêt.
func (j *job) lay(ctx context.Context, t transfer, values map[string][]byte, claim func(context.Context, string, int64) error) error {
	for _, s := range t.secrets {
		if err := j.b.Secret(ctx, s.to, entry, values[s.id]); err != nil {
			return err
		}
	}
	for _, x := range t.configs {
		if err := j.b.File(ctx, x.to, entry, x.data); err != nil {
			return err
		}
	}
	for _, v := range j.m.Volumes {
		j.show("Création du volume "+v.To, 0)
		if err := claim(ctx, v.To, 2*v.Bytes); err != nil {
			return err
		}
	}
	for i, p := range t.parts {
		j.show("Création de "+p.draft.Name, 0)
		id, err := j.b.Build(ctx, p.from, p.draft, p.probed, t.order.Auths[strings.SplitN(p.from.Image, "@", 2)[0]])
		if err != nil {
			return core.Refusal(p.from.Name + " : " + err.Error())
		}
		j.m.Services[i].To = id
	}
	for _, c := range t.calls {
		j.show("Passage vers "+t.order.Names[c.to], 0)
		if err := j.passage(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// try lance la copie, sauf ce qui agirait en double.
func (j *job) try(ctx context.Context) error {
	tried := []string{}
	for _, s := range j.m.Services {
		if s.Try {
			tried = append(tried, s.As)
			if err := j.b.Scale(ctx, s.As, s.Replicas); err != nil {
				return err
			}
		}
	}
	j.m.State = core.MoveTrial
	j.show("Démarrage de la copie", 0)
	// Un service qui ne démarre pas se corrige pendant l'essai : la copie reste.
	if err := j.retarget(ctx, true); err != nil {
		j.m.Problem = err.Error()
	}
	for _, n := range tried {
		if err := j.b.Ready(ctx, n); err != nil {
			j.m.Problem = strings.TrimSpace(j.m.Problem + " " + err.Error())
		}
	}
	j.check(ctx, true)
	return ctx.Err()
}

func (j *job) passage(ctx context.Context, c call) error {
	relay, err := j.f.Reader.OpenRelay(ctx, core.RelayOrder{Service: c.to, Target: c.port})
	if err != nil {
		return err
	}
	from := ""
	for _, s := range j.m.Services {
		if s.From == c.from {
			from = s.To
		}
	}
	id, err := j.b.Passage(ctx, core.PassageSpec{Order: core.PassageOrder{From: from, To: c.to, Target: c.port, Name: c.name}, Relay: relay})
	if err != nil {
		if relay.Fresh {
			err = errors.Join(err, j.f.Reader.CloseLocal(context.WithoutCancel(ctx), relay.Port))
		}
		return err
	}
	j.m.Passages = append(j.m.Passages, core.MovePassage{ID: id, Port: relay.Port})
	return j.save(ctx, j.m.State)
}

// haul recopie tous les volumes, vers Kubernetes ou en sens inverse.
func (j *job) haul(ctx context.Context, freeze, back bool) error {
	for _, v := range j.m.Volumes {
		folder, err := j.b.Folder(ctx, v.To)
		if err != nil {
			return err
		}
		if folder == "" {
			return core.Refusal("Le volume " + v.To + " n'est pas prêt dans Kubernetes.")
		}
		from, to := swarm.Haul{Source: v.From, Folder: v.Folder}, swarm.Haul{Source: folder, Folder: true}
		if back {
			from, to = to, from
		}
		step := "Copie des données de " + v.From
		if swarm.Anonymous(v.From) {
			step = "Copie des données de " + v.To
		}
		j.show(step, 0)
		if err := j.f.Reader.Carry(ctx, from, to, freeze, func(p int) { j.show(step, p) }); err != nil {
			return err
		}
	}
	return nil
}

func (j *job) clear(ctx context.Context) error {
	names := []string{}
	for _, s := range j.m.Services {
		names = append(names, s.As)
	}
	k, _ := j.f.kube.Snapshot()
	for _, p := range j.m.Passages {
		if err := j.b.DropPassage(ctx, p.ID); err != nil {
			return err
		}
		if slices.ContainsFunc(k.Passages, func(x core.Passage) bool { return x.ID != p.ID && x.Port == p.Port }) {
			continue
		}
		if err := j.f.Reader.CloseLocal(ctx, p.Port); err != nil && !errors.Is(err, core.ErrNotFound) {
			return err
		}
	}
	return j.b.Clear(ctx, j.m.Fresh, names)
}

// StepMove fait avancer un passage déjà copié.
func (f *Fleet) StepMove(ctx context.Context, o core.MoveStep) error {
	if f.Reader.Raising(ctx, o.ID) {
		return f.Reader.StepRaise(ctx, o)
	}
	k, _ := f.kube.Snapshot()
	f.overlay(&k)
	i := slices.IndexFunc(k.Moves, func(m core.Move) bool { return m.ID == o.ID })
	if i < 0 || k.Moves[i].State == core.MoveEnding && !k.Moves[i].Busy {
		return f.dismiss(o)
	}
	m := k.Moves[i]
	if m.Busy {
		return errMoving
	}
	nothing := func(context.Context, *job) error { return nil }
	switch {
	case o.Action == core.MoveSwitch && m.State == core.MoveTrial:
		return f.work(m, func(ctx context.Context, j *job) error { return j.ready(ctx, o) }, func(ctx context.Context, j *job) error { return j.swap(ctx, o) })
	case o.Action == core.MoveReturn && m.State == core.MoveLive:
		return f.work(m, nothing, func(ctx context.Context, j *job) error { return j.back(ctx, o) })
	case o.Action == core.MoveReturn && m.State == core.MoveSwitching:
		// La bascule et le retour ont échoué : Kubernetes n'a rien servi, Swarm réessaie.
		return f.work(m, nothing, func(ctx context.Context, j *job) error {
			err := errors.Join(j.unroute(ctx, o.Domains), j.give(ctx, false))
			state := core.MoveTrial
			if j.m.Problem = ""; err != nil {
				j.m.Problem, state = j.m.Origin()+" n'a pas pu reprendre : "+err.Error(), core.MoveSwitching
			}
			return errors.Join(err, j.save(ctx, state))
		})
	case o.Action == core.MoveDrop && (m.State == core.MoveTrial || m.State == core.MoveCopying):
		return f.work(m, nothing, func(ctx context.Context, j *job) error {
			j.show("Retrait de la copie", 0)
			err := j.clear(ctx)
			if err != nil {
				j.m.Problem = err.Error()
				return errors.Join(err, j.save(ctx, j.m.State))
			}
			return nil
		})
	case o.Action == core.MoveFinish && m.State == core.MoveLive:
		return f.work(m, nothing, func(ctx context.Context, j *job) error { return j.finish(ctx, o) })
	}
	return core.Refusal("Cette étape n'est plus possible. Rechargez la page.")
}

// dismiss ferme un échec dont il ne reste que le message.
func (f *Fleet) dismiss(o core.MoveStep) error {
	f.moves.mu.Lock()
	defer f.moves.mu.Unlock()
	if f.lost == nil || f.lost.ID != o.ID || o.Action != core.MoveDrop {
		return core.ErrNotFound
	}
	f.lost = nil
	go f.ring() // le verrou est pris
	return nil
}

// ready contrôle que rien n'a changé depuis la copie.
func (j *job) ready(ctx context.Context, o core.MoveStep) error {
	for _, s := range j.m.Services {
		if !j.f.Reader.Unchanged(ctx, s.From, s.Print) {
			return core.Refusal(s.Name + " a été modifié ou supprimé depuis la copie. Retirez la copie, puis recommencez.")
		}
	}
	return j.catchUp(ctx, o.Proxies)
}

func (j *job) froms() (ids, names []string) {
	for _, s := range j.m.Services {
		ids, names = append(ids, s.From), append(names, s.As)
	}
	return ids, names
}

// swap passe la main à Kubernetes. Au moindre échec, Swarm reprend.
func (j *job) swap(ctx context.Context, o core.MoveStep) error {
	j.m.Problem = ""
	j.before(ctx)
	err := j.save(ctx, core.MoveSwitching)
	if err != nil {
		return err
	}
	if err = j.take(ctx); err == nil {
		if err = j.save(ctx, core.MoveRouting); err == nil {
			err = j.route(ctx, o.Domains)
		}
	}
	if err == nil {
		j.m.At = time.Now()
		return j.save(ctx, core.MoveLive)
	}
	reason := err.Error()
	ctx = context.WithoutCancel(ctx)
	if rerr := j.unroute(ctx, o.Domains); rerr != nil {
		reason += " Un domaine n'a pas pu revenir à son ancienne cible : " + rerr.Error()
	}
	if rerr := j.give(ctx, false); rerr != nil {
		j.m.Problem = reason + " Le retour à " + j.m.Origin() + " a échoué aussi : " + rerr.Error()
		return errors.Join(err, rerr, j.save(ctx, core.MoveSwitching))
	}
	j.m.Problem = reason + " " + j.m.Origin() + " a repris, rien n'est perdu."
	return errors.Join(err, j.save(ctx, core.MoveTrial))
}

// take arrête Swarm, copie les derniers changements et démarre Kubernetes.
func (j *job) take(ctx context.Context) error {
	ids, names := j.froms()
	j.show("Arrêt de la copie d'essai", 0)
	for _, n := range names {
		if err := j.b.Scale(ctx, n, 0); err != nil {
			return err
		}
	}
	if err := j.b.Emptied(ctx, names); err != nil {
		return err
	}
	j.show("Arrêt des services dans "+j.m.Origin(), 0)
	for _, id := range ids {
		if err := j.f.Reader.Park(ctx, id); err != nil {
			return err
		}
	}
	if err := j.f.Reader.Emptied(ctx, ids); err != nil {
		return err
	}
	if err := j.haul(ctx, false, false); err != nil {
		return err
	}
	return j.launch(ctx)
}

func (j *job) launch(ctx context.Context) error {
	for _, s := range j.m.Services {
		if err := j.b.Scale(ctx, s.As, s.Replicas); err != nil {
			return err
		}
	}
	if err := j.retarget(ctx, false); err != nil {
		return err
	}
	for _, s := range j.m.Services {
		j.show("Démarrage de "+s.As, 0)
		if err := j.b.Ready(ctx, s.As); err != nil {
			return err
		}
	}
	if err := j.check(ctx, false); err != nil {
		return err
	}
	for _, s := range j.m.Services {
		if len(s.Published) > 0 {
			j.show("Ouverture des ports publics", 0)
			if err := j.b.Publish(ctx, s.As, s.Published); err != nil {
				return err
			}
		}
	}
	return nil
}

// give rend la main à Swarm. data ramène d'abord ce que Kubernetes a écrit.
func (j *job) give(ctx context.Context, data bool) error {
	ids, names := j.froms()
	j.show("Arrêt des services dans Kubernetes", 0)
	for _, s := range j.m.Services {
		if len(s.Published) > 0 {
			if err := j.b.Unpublish(ctx, s.As); err != nil {
				return err
			}
		}
		if err := j.b.Scale(ctx, s.As, 0); err != nil {
			return err
		}
	}
	if data {
		if err := j.b.Emptied(ctx, names); err != nil {
			return err
		}
		if err := j.haul(ctx, false, true); err != nil {
			return err
		}
	}
	j.show("Redémarrage des services dans "+j.m.Origin(), 0)
	for _, s := range j.f.Reader.InOrder(ctx, j.m.Services) {
		if err := j.f.Reader.Unpark(ctx, s); err != nil {
			return err
		}
	}
	if data {
		// Avant d'attendre : avec les noms de Kubernetes, NPM ne démarrerait pas.
		if err := j.restore(ctx); err != nil {
			return err
		}
	}
	return j.f.Reader.Serving(ctx, ids)
}

// back revient à Swarm sur demande. Les domaines attendent que Swarm réponde.
func (j *job) back(ctx context.Context, o core.MoveStep) error {
	j.m.Problem, j.proxies = "", o.Proxies
	if err := j.save(ctx, core.MoveReturning); err != nil {
		return err
	}
	err := j.give(ctx, o.Data)
	if err == nil {
		err = j.unroute(ctx, o.Domains)
	}
	if err == nil {
		return j.save(ctx, core.MoveTrial)
	}
	// Kubernetes a encore toutes les données : il reprend.
	j.m.Problem = err.Error()
	ctx = context.WithoutCancel(ctx)
	again := func() error {
		ids, _ := j.froms()
		for _, id := range ids {
			if err := j.f.Reader.Park(ctx, id); err != nil {
				return err
			}
		}
		if err := j.f.Reader.Emptied(ctx, ids); err != nil {
			return err
		}
		return errors.Join(j.launch(ctx), j.route(ctx, o.Domains))
	}()
	if again != nil {
		j.m.Problem += " Kubernetes n'a pas pu reprendre non plus : " + again.Error()
	} else {
		j.m.Problem += " Kubernetes a repris, rien n'est perdu."
	}
	return errors.Join(err, again, j.save(ctx, core.MoveLive))
}

// route envoie les domaines de NPM vers Kubernetes, en retenant leur ancienne cible.
func (j *job) route(ctx context.Context, list []core.MoveDomain) error {
	for _, d := range list {
		i := slices.IndexFunc(j.m.Services, func(s core.MoveService) bool { return s.From == d.Service || s.To == d.Service })
		if i < 0 {
			continue
		}
		j.show("Bascule de "+strings.Join(d.Order.Names, ", "), 0)
		host, err := j.b.Address(ctx, j.m.Services[i].As)
		if err != nil {
			return err
		}
		known := slices.ContainsFunc(j.m.Domains, func(x core.MovedDomain) bool { return x.NPM == d.NPM && x.ID == d.Order.ID })
		if !known {
			j.m.Domains = append(j.m.Domains, core.MovedDomain{NPM: d.NPM, ID: d.Order.ID, Host: d.Order.Host, Port: d.Order.Port})
			if err := j.save(ctx, j.m.State); err != nil {
				return err
			}
		}
		if j.f.kube.Has(d.NPM) {
			host = core.KubeHost(j.m.Services[i].As + "." + j.m.Space)
		}
		order := d.Order
		order.Host = host
		if err := j.f.SaveDomain(ctx, d.NPM, order); err != nil {
			return core.Refusal("NPM n'a pas changé la cible de " + strings.Join(order.Names, ", ") + " : " + err.Error())
		}
	}
	return nil
}

// unroute remet les domaines sur leur ancienne cible.
func (j *job) unroute(ctx context.Context, list []core.MoveDomain) error {
	for _, d := range list {
		i := slices.IndexFunc(j.m.Domains, func(x core.MovedDomain) bool { return x.NPM == d.NPM && x.ID == d.Order.ID })
		if i < 0 {
			continue
		}
		j.show("Retour de "+strings.Join(d.Order.Names, ", "), 0)
		order := d.Order
		order.Host, order.Port = j.m.Domains[i].Host, j.m.Domains[i].Port
		if err := j.f.SaveDomain(ctx, d.NPM, order); err != nil {
			return core.Refusal(strings.Join(order.Names, ", ") + " : " + err.Error())
		}
		j.m.Domains = slices.Delete(j.m.Domains, i, i+1)
	}
	return nil
}

// finish retire les originaux de Swarm. Leurs volumes restent, sauf ceux choisis.
func (j *job) finish(ctx context.Context, o core.MoveStep) error {
	fail := func(err error) error {
		j.m.Problem = err.Error()
		return errors.Join(err, j.save(ctx, core.MoveLive))
	}
	for _, s := range j.m.Services {
		j.show("Retrait de "+s.Name, 0)
		if err := j.f.Reader.RunService(ctx, s.From, core.ServiceOrder{Action: core.ActionRemove}); err != nil && !errors.Is(err, core.ErrNotFound) {
			return fail(err)
		}
	}
	for _, v := range o.Volumes {
		if !slices.ContainsFunc(j.m.Volumes, func(x core.MoveVolume) bool { return x.From == v && !x.Folder }) {
			continue
		}
		j.show("Retrait du volume "+v, 0)
		if err := j.f.Reader.DropVolume(ctx, v); err != nil && !errors.Is(err, core.ErrNotFound) {
			return fail(err)
		}
	}
	j.sweep(ctx, o.Spare)
	return j.b.Forget(ctx)
}

// mend reprend un passage que l'arrêt de l'agent a coupé en pleine étape.
func (f *Fleet) mend() {
	k, _ := f.kube.Snapshot()
	for _, m := range k.Moves {
		nothing := func(context.Context, *job) error { return nil }
		var run func(context.Context, *job) error
		switch m.State {
		case core.MoveCopying:
			run = func(ctx context.Context, j *job) error {
				if err := j.clear(ctx); err != nil {
					return err
				}
				f.failed(j.m, "La copie a été interrompue par l'arrêt de Nexora. Elle a été retirée, rien n'a changé dans "+j.m.Origin()+".")
				return nil
			}
		case core.MoveSwitching:
			run = func(ctx context.Context, j *job) error {
				err := j.give(ctx, false)
				j.m.Problem = "La bascule a été interrompue par l'arrêt de Nexora. " + j.m.Origin() + " a repris, rien n'est perdu."
				state := core.MoveTrial
				if err != nil {
					j.m.Problem, state = "La bascule a été interrompue, et "+j.m.Origin()+" n'a pas pu reprendre : "+err.Error(), core.MoveSwitching
				}
				return errors.Join(err, j.save(ctx, state))
			}
		case core.MoveRouting:
			run = func(ctx context.Context, j *job) error {
				j.m.Problem = "Nexora s'est arrêté pendant le changement des domaines. Vérifiez leur cible dans la page Domaines."
				return j.save(ctx, core.MoveLive)
			}
		case core.MoveReturning:
			run = func(ctx context.Context, j *job) error {
				// Kubernetes a toutes les données. Swarm n'en a peut-être qu'une partie.
				ids, _ := j.froms()
				err := errors.Join(func() error {
					for _, id := range ids {
						if err := f.Reader.Park(ctx, id); err != nil {
							return err
						}
					}
					return f.Reader.Emptied(ctx, ids)
				}(), j.launch(ctx))
				j.m.Problem = "Le retour à " + j.m.Origin() + " a été interrompu par l'arrêt de Nexora. Kubernetes a repris. Vérifiez la cible de vos domaines."
				return errors.Join(err, j.save(ctx, core.MoveLive))
			}
		default:
			continue
		}
		if err := f.work(m, nothing, run); err != nil {
			slog.Error("reprendre un passage interrompu", "erreur", err)
		}
		return // un seul à la fois peut travailler, donc un seul a pu être coupé
	}
}

// Settle attend la fin du travail en cours, le temps qu'accorde l'arrêt.
func (f *Fleet) Settle() {
	f.moves.mu.Lock()
	if f.moves.stop != nil {
		f.moves.stop()
	}
	f.moves.mu.Unlock()
	f.Reader.Settle()
}
