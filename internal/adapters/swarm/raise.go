package swarm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Un passage de Compose à Swarm garde les mêmes volumes, sur le même serveur. Il
// n'y a donc rien à copier, mais pas d'essai possible non plus : deux bases ne
// peuvent pas écrire dans le même volume. La coupure dure un arrêt et un
// démarrage, et Compose reprend si Swarm n'y arrive pas.

const (
	raisePrefix = ownStack + "_passage_"
	labelRaise  = "nexora.move" // état du passage, gardé dans Swarm lui-même
	raiseWait   = 5 * time.Minute
	siteWait    = 40 * time.Second
	steadyFor   = 8 * time.Second // un service qui tombe au démarrage tombe avant
	tooMany     = 4               // échecs de suite avant de renoncer
)

type raising struct {
	mu   sync.Mutex
	now  *core.Move
	lost *core.Move // échec dont il ne reste que le message
	stop context.CancelFunc
	wait sync.WaitGroup
	tell func()
}

func (r *Reader) OnRaise(changed func()) {
	r.raise.mu.Lock()
	r.raise.tell = changed
	r.raise.mu.Unlock()
}

func (r *Reader) ringRaise() {
	r.raise.mu.Lock()
	tell := r.raise.tell
	r.raise.mu.Unlock()
	if tell != nil {
		tell()
	}
}

func (r *Reader) settleRaise() {
	r.raise.mu.Lock()
	defer r.raise.mu.Unlock()
	if r.raise.stop != nil {
		r.raise.stop()
	}
}

// lift est un passage prêt à partir.
type lift struct {
	plan  core.MovePlan
	units []composeUnit
	nets  []liftNet
}

// liftNet est un réseau à créer pour remplacer celui d'un projet, que Swarm ne
// peut pas rejoindre. guests y entrent aussi, avec les noms qu'ils ont dans
// l'ancien : ils ne changent pas de place, mais appellent les services déplacés
// ou sont appelés par eux.
type liftNet struct {
	from   network.Summary
	name   string
	guests []container.Summary
}

func (r *Reader) PlanRaise(ctx context.Context, o core.MoveOrder) (core.MovePlan, error) {
	l, err := r.planRaise(ctx, o)
	return l.plan, err
}

func (r *Reader) planRaise(ctx context.Context, o core.MoveOrder) (lift, error) {
	l := lift{plan: core.MovePlan{
		Space: o.Space, Services: []core.MoveItem{}, Volumes: []core.MoveVolume{}, Secrets: []string{}, Configs: []string{},
		Passages: []core.MoveCall{}, Left: []core.MoveCall{}, Domains: []string{}, Turns: []core.MovedTurn{}, Closed: []int{}, Refused: []string{},
		Networks: []string{}, Joined: []string{}, Loose: []string{},
	}}
	if !validName.MatchString(o.Space) || core.Reserved(o.Space) {
		return l, core.Refusal("Le nom d'une stack contient des lettres sans accent, des chiffres et des tirets, et ne commence pas par nexora.")
	}
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return l, err
	}
	found, err := r.composedOf(ctx, o.Services)
	if err != nil {
		return l, err
	}
	l.units = inOrder(found)
	services, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return l, err
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return l, err
	}
	all, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return l, err
	}
	prints := []string{}
	for i := range l.units {
		c := &l.units[i]
		r.finishUnit(c, o.Space, info.Info.Swarm.NodeID, info.Info.Swarm.Nodes > 1)
		for _, x := range all.Items {
			own, ok := localOf(x.Labels)
			if ok = ok && x.Labels[labelService] == "" && own.Service == c.full(); ok && own.Kube {
				c.refused = append(c.refused, "des services de Kubernetes l'appellent par un passage. Retirez ce passage, puis recréez-le vers le service Swarm.")
			} else if ok {
				c.locals = append(c.locals, core.MoveLocal{Port: own.Port, Target: own.Target, Relay: true})
			}
			if slices.ContainsFunc(c.list, func(y container.InspectResponse) bool { return x.HostConfig.NetworkMode == "container:"+y.ID }) {
				c.refused = append(c.refused, strings.TrimPrefix(x.Names[0], "/")+" partage son réseau (network_mode). Swarm ne sait pas le faire.")
			}
		}
		for _, p := range c.locals {
			c.notes = core.AddOnce(c.notes, fmt.Sprintf("Son port %d reste joignable depuis le serveur seulement, par l'accès local de Nexora.", p.Port))
		}
		if slices.ContainsFunc(services.Items, func(s swarm.Service) bool { return s.Spec.Name == c.spec.Name }) {
			c.refused = append(c.refused, "un service Swarm s'appelle déjà « "+c.spec.Name+" ». Choisissez un autre nom de stack.")
		}
		l.addVolumes(*c)
		prints = append(prints, c.sum)
	}
	for i := range l.units {
		l.join(&l.units[i], o, networks.Items, all.Items, info.Info.Swarm.NodeID)
	}
	for _, c := range l.units {
		for _, why := range c.refused {
			l.plan.Refused = append(l.plan.Refused, c.full()+" : "+why)
		}
		tag, _, _ := strings.Cut(imageOf(c.spec), "@")
		n := len(c.list)
		if c.running == 0 {
			n = 0
		}
		l.plan.Services = append(l.plan.Services, core.MoveItem{ID: c.id, Name: c.full(), To: c.spec.Name, Image: tag, Replicas: n,
			Ports: append([]core.DraftPort{}, c.ports...), Notes: append([]string{}, c.notes...)})
	}
	slices.SortFunc(l.plan.Services, func(a, b core.MoveItem) int { return cmp.Compare(a.Name, b.Name) })
	for _, n := range l.nets {
		l.plan.Networks = append(l.plan.Networks, n.name)
		for _, g := range n.guests {
			l.plan.Joined = core.AddOnce(l.plan.Joined, strings.TrimPrefix(g.Names[0], "/"))
		}
	}
	slices.Sort(l.plan.Joined)
	for _, p := range o.Proxies {
		l.plan.Sites += len(p.Sites)
	}
	raw, err := json.Marshal([]any{l.plan, prints})
	sum := sha256.Sum256(raw)
	l.plan.Print = hex.EncodeToString(sum[:])
	// Hors de l'empreinte : un conteneur qui écrit ne change pas l'accord donné.
	for _, c := range l.units {
		boxes := []string{}
		for _, x := range c.list {
			boxes = append(boxes, x.ID)
		}
		if list := r.loose(ctx, boxes); len(list) > 0 {
			l.plan.Loose = append(l.plan.Loose, core.LooseText(c.full(), list))
		}
	}
	return l, err
}

// finishUnit donne au service sa place dans la stack d'arrivée.
func (r *Reader) finishUnit(c *composeUnit, stack, node string, several bool) {
	c.spec.Name = stack + "_" + c.name
	c.spec.Labels[labelStack], c.spec.TaskTemplate.ContainerSpec.Labels[labelStack] = stack, stack
	s := c.spec.TaskTemplate.ContainerSpec
	for _, e := range append(slices.Clone(s.Env), s.Hostname) {
		if strings.Contains(e, "{{") {
			name, _, _ := strings.Cut(e, "=")
			c.refused = append(c.refused, "« "+name+" » contient « {{ », que Swarm prendrait pour un modèle à remplir.")
		}
	}
	if c.sick {
		c.refused = append(c.refused, "son contrôle de santé échoue déjà. Swarm l'arrêterait en boucle : corrigez-le d'abord.")
	}
	if several && (c.local || len(c.ports)+len(c.locals)+len(s.Mounts) > 0) {
		c.spec.TaskTemplate.Placement = &swarm.Placement{Constraints: []string{"node.id==" + node}}
		c.notes = append(c.notes, "Il reste sur ce serveur : ses données, ses ports ou son image n'existent pas sur les autres.")
	}
	if slices.ContainsFunc(r.Cuts(), func(x core.Cut) bool { return x.Compose && x.Name == c.full() }) {
		c.notes = append(c.notes, "Son accès à Internet est limité. Swarm n'aura pas cette limite : remettez-la sur sa fiche après le passage.")
	}
	if c.running == 0 {
		c.notes = append(c.notes, "Il est à l'arrêt. Il le restera dans Swarm, jusqu'à ce que vous le démarriez.")
	}
}

func (l *lift) addVolumes(c composeUnit) {
	for _, m := range c.spec.TaskTemplate.ContainerSpec.Mounts {
		if m.Source == "" || systemPath(m.Source) || slices.ContainsFunc(l.plan.Volumes, func(v core.MoveVolume) bool { return v.From == m.Source }) {
			continue
		}
		l.plan.Volumes = append(l.plan.Volumes, core.MoveVolume{From: m.Source, To: m.Source, Folder: string(m.Type) == "bind"})
	}
}

// join choisit les réseaux du service dans Swarm. Un réseau de projet n'existe que
// sur un serveur : un jumeau le remplace.
func (l *lift) join(c *composeUnit, o core.MoveOrder, networks []network.Summary, all []container.Summary, node string) {
	t := &c.spec.TaskTemplate
	for _, n := range c.nets {
		i := slices.IndexFunc(networks, func(x network.Summary) bool { return x.Name == n.name })
		switch {
		case n.name == "host":
			t.Networks = append(t.Networks, swarm.NetworkAttachmentConfig{Target: "host"})
			continue
		case n.name == "none" || n.name == "bridge":
			continue // sans nom : personne ne pouvait l'y joindre
		case i < 0:
			c.refused = append(c.refused, "son réseau "+n.name+" n'existe plus. Relancez d'abord ce projet.")
			continue
		}
		net := networks[i]
		if net.Scope == "swarm" {
			t.Networks = append(t.Networks, swarm.NetworkAttachmentConfig{Target: net.ID, Aliases: n.names})
			continue
		}
		if net.Driver != "bridge" {
			c.refused = append(c.refused, "son réseau "+n.name+" est de type « "+net.Driver+" », que Swarm ne sait pas remplacer.")
			continue
		}
		at := slices.IndexFunc(l.nets, func(x liftNet) bool { return x.from.ID == net.ID })
		if at < 0 {
			at = len(l.nets)
			l.nets = append(l.nets, liftNet{from: net, name: twin(o.Space, net, networks), guests: guests(net, all, node, o.Services)})
		}
		t.Networks = append(t.Networks, swarm.NetworkAttachmentConfig{Target: l.nets[at].name, Aliases: n.names})
	}
}

// twin nomme le réseau qui remplace celui d'un projet.
func twin(stack string, net network.Summary, networks []network.Summary) string {
	base := cmp.Or(net.Labels["com.docker.compose.network"], net.Name)
	name := stack + "_" + base
	for n := 1; slices.ContainsFunc(networks, func(x network.Summary) bool { return x.Name == name }); n++ {
		if name = stack + "_" + base + "_swarm"; n > 1 {
			name += strconv.Itoa(n)
		}
	}
	return name
}

// guests liste ce qui reste sur un réseau quand les services le quittent.
func guests(net network.Summary, all []container.Summary, node string, moved []string) []container.Summary {
	out := []container.Summary{}
	for _, c := range all {
		if c.Labels[labelStack] == ownStack || c.Labels[labelService] != "" || slices.Contains(moved, composeID(node, c.Labels)) {
			continue
		}
		if on(c, network.Network{ID: net.ID, Name: net.Name}) {
			out = append(out, c)
		}
	}
	return out
}

// raiseJob est un passage au travail.
type raiseJob struct {
	r *Reader
	m core.Move
	// proxies porte les accès aux NPM qui servent ces services. Ils ne sont pas enregistrés.
	proxies []core.MoveProxy
}

func (j *raiseJob) show(step string) {
	j.m.Busy, j.m.Step = true, step
	j.r.raise.mu.Lock()
	m := j.m
	m.Services = slices.Clone(m.Services)
	j.r.raise.now = &m
	j.r.raise.mu.Unlock()
	j.r.ringRaise()
}

func (j *raiseJob) save(ctx context.Context, state core.MoveState) error {
	j.m.State = state
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	m := j.m
	m.Busy, m.Step, m.Percent = false, "", 0
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	spec := swarm.ConfigSpec{Annotations: swarm.Annotations{Name: raisePrefix + m.ID, Labels: map[string]string{labelStack: ownStack, labelRaise: string(raw)}}, Data: []byte("Passage de Compose à Swarm\n")}
	old, err := j.r.docker.ConfigInspect(ctx, spec.Name, client.ConfigInspectOptions{})
	if errdefs.IsNotFound(err) {
		_, err = j.r.docker.ConfigCreate(ctx, client.ConfigCreateOptions{Spec: spec})
		return err
	}
	if err != nil {
		return err
	}
	_, err = j.r.docker.ConfigUpdate(ctx, old.Config.ID, client.ConfigUpdateOptions{Version: old.Config.Version, Spec: spec})
	return err
}

func (j *raiseJob) forget(ctx context.Context) error {
	_, err := j.r.docker.ConfigRemove(ctx, raisePrefix+j.m.ID, client.ConfigRemoveOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// saved lit les passages gardés dans Swarm.
func (r *Reader) savedRaises(ctx context.Context) ([]core.Move, error) {
	out := []core.Move{}
	list, err := r.docker.ConfigList(ctx, client.ConfigListOptions{Filters: client.Filters{}.Add("label", labelRaise)})
	if err != nil {
		return out, err
	}
	for _, c := range list.Items {
		var m core.Move
		if json.Unmarshal([]byte(c.Spec.Labels[labelRaise]), &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b core.Move) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// raises décrit les passages en cours, travail compris.
func (r *Reader) raises(ctx context.Context, node string, list []container.Summary) []core.Move {
	out, err := r.savedRaises(ctx)
	if err != nil {
		slog.Warn("lire les passages vers Swarm", "erreur", err)
	}
	for i, m := range out {
		if m.State != core.MoveLive {
			continue
		}
		for _, c := range list {
			if c.State == container.StateRunning && slices.ContainsFunc(m.Services, func(s core.MoveService) bool { return s.From == composeID(node, c.Labels) }) {
				out[i].Problem = "Les anciens conteneurs de Compose ont été relancés à côté de Swarm, sur les mêmes données. Arrêtez-les vite : " + strings.TrimPrefix(c.Names[0], "/") + "."
				break
			}
		}
	}
	r.raise.mu.Lock()
	defer r.raise.mu.Unlock()
	if r.raise.lost != nil {
		out = append(out, *r.raise.lost)
	}
	if now := r.raise.now; now != nil {
		if i := slices.IndexFunc(out, func(m core.Move) bool { return m.ID == now.ID }); i >= 0 {
			out[i] = *now
		} else {
			out = append(out, *now)
		}
	}
	return out
}

const errRaising = core.Refusal("Un autre passage est en cours. Attendez qu'il se termine.")

func (r *Reader) workRaise(m core.Move, begin, run func(ctx context.Context, j *raiseJob) error) error {
	r.raise.mu.Lock()
	if r.raise.now != nil {
		r.raise.mu.Unlock()
		return errRaising
	}
	m.Busy = true
	first := m
	r.raise.now, r.raise.lost = &first, nil
	ctx, stop := context.WithTimeout(context.Background(), time.Hour)
	r.raise.stop = stop
	r.raise.mu.Unlock()
	j := &raiseJob{r: r, m: m}
	end := func() {
		stop()
		r.raise.mu.Lock()
		r.raise.now = nil
		r.raise.mu.Unlock()
		r.ringRaise()
	}
	if err := begin(ctx, j); err != nil {
		end()
		return err
	}
	r.raise.wait.Go(func() {
		defer end()
		if err := run(ctx, j); err != nil {
			slog.Error("passage de Compose à Swarm", "stack", m.Space, "erreur", err)
		}
	})
	return nil
}

// Raise fait passer des services Compose à Swarm. Elle rend la main tout de
// suite : l'avancement se lit dans les passages.
func (r *Reader) Raise(ctx context.Context, o core.MoveOrder) error {
	l, err := r.planRaise(ctx, o)
	switch {
	case err != nil:
		return err
	case len(l.plan.Refused) > 0:
		return core.Refusal(strings.Join(l.plan.Refused, " "))
	case o.Print != l.plan.Print:
		return core.Refusal("Quelque chose a changé depuis l'aperçu. Vérifiez-le de nouveau avant de confirmer.")
	}
	m := core.Move{ID: strconv.FormatInt(time.Now().UnixMilli(), 36), Source: core.KindCompose, Target: core.KindSwarm, Space: o.Space, State: core.MoveCopying, At: time.Now(),
		Services: []core.MoveService{}, Volumes: l.plan.Volumes, Passages: []core.MovePassage{}, Domains: []core.MovedDomain{}, Turns: []core.MovedTurn{}, Sites: []core.MovedSite{}, Networks: l.plan.Networks}
	for _, c := range l.units {
		n := len(c.list)
		if c.running == 0 {
			n = 0
		}
		m.Services = append(m.Services, core.MoveService{From: c.id, Name: c.full(), As: c.spec.Name, Replicas: n, Try: n > 0,
			Published: append([]core.DraftPort{}, c.ports...), Print: c.sum, Restart: c.restart, Locals: append([]core.MoveLocal{}, c.locals...)})
	}
	return r.workRaise(m, func(ctx context.Context, j *raiseJob) error {
		j.proxies = o.Proxies
		return j.save(ctx, core.MoveCopying)
	}, func(ctx context.Context, j *raiseJob) error {
		err := j.build(ctx, l, o)
		if err == nil {
			err = j.swap(ctx)
		}
		if err == nil {
			j.m.At = time.Now()
			return j.save(ctx, core.MoveLive)
		}
		return errors.Join(err, j.undo(context.WithoutCancel(ctx), err.Error()))
	})
}

// build crée tout dans Swarm, à l'arrêt. Compose sert encore.
func (j *raiseJob) build(ctx context.Context, l lift, o core.MoveOrder) error {
	j.r.ops.Lock()
	defer j.r.ops.Unlock()
	made := map[string]string{}
	for _, n := range l.nets {
		j.show("Création du réseau " + n.name)
		res, err := j.r.docker.NetworkCreate(ctx, n.name, client.NetworkCreateOptions{Driver: "overlay", Attachable: true, Internal: n.from.Internal, Labels: map[string]string{labelStack: o.Space}})
		if err != nil {
			return explain(err)
		}
		made[n.name] = res.ID
		for _, g := range n.guests {
			j.show("Entrée de " + strings.TrimPrefix(g.Names[0], "/") + " dans ce réseau")
			if err := j.r.invite(ctx, network.Network{ID: res.ID, Name: n.name, Scope: "swarm", Attachable: true}, g, n.from); err != nil {
				return core.Refusal(strings.TrimPrefix(g.Names[0], "/") + " n'a pas pu entrer dans le réseau " + n.name + " : " + err.Error())
			}
		}
	}
	for _, c := range l.units {
		j.show("Création de " + c.spec.Name)
		spec := c.spec
		for i, n := range spec.TaskTemplate.Networks {
			spec.TaskTemplate.Networks[i].Target = cmp.Or(made[n.Target], n.Target)
		}
		tag, _, _ := strings.Cut(imageOf(spec), "@")
		none := uint64(0)
		spec.Mode.Replicated = &swarm.ReplicatedService{Replicas: &none}
		spec.Labels[labelReplicas] = strconv.Itoa(len(c.list))
		spec.EndpointSpec = &swarm.EndpointSpec{Mode: swarm.ResolutionModeVIP}
		res, err := j.r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, EncodedRegistryAuth: encodeAuth(o.Auths[tag])})
		if err != nil {
			return core.Refusal(c.full() + " : " + explain(err).Error())
		}
		i := slices.IndexFunc(j.m.Services, func(s core.MoveService) bool { return s.From == c.id })
		j.m.Services[i].To = res.ID
	}
	return j.save(ctx, core.MoveCopying)
}

// invite fait entrer un conteneur dans le nouveau réseau, avec les noms qu'il
// porte dans l'ancien.
func (r *Reader) invite(ctx context.Context, net network.Network, c container.Summary, old network.Summary) error {
	names := []string{}
	if res, err := r.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{}); err == nil && res.Container.NetworkSettings != nil {
		if e := res.Container.NetworkSettings.Networks[old.Name]; e != nil {
			names = slices.DeleteFunc(slices.Clone(e.Aliases), func(a string) bool { return a == "" || strings.HasPrefix(c.ID, a) })
		}
	}
	if err := r.connect(ctx, net, []container.Summary{c}, names); err != nil {
		return err
	}
	if c.Labels[labelComposed] != "" {
		// Recréé par Compose, il perdrait ce réseau : Nexora saura le remettre.
		r.rememberNetwork([]container.Summary{c}, net.Name, names, true)
	}
	return nil
}

// swap arrête Compose et démarre Swarm.
func (j *raiseJob) swap(ctx context.Context) error {
	for _, s := range j.m.Services {
		if !j.r.Unchanged(ctx, s.From, s.Print) {
			return core.Refusal(s.Name + " a été modifié pendant la préparation.")
		}
	}
	j.before(ctx)
	if err := j.save(ctx, core.MoveSwitching); err != nil {
		return err
	}
	j.show("Arrêt des services dans Compose")
	ids, live := []string{}, []core.MoveService{}
	errs := make([]error, len(j.m.Services))
	var wg sync.WaitGroup
	for i, s := range j.m.Services {
		ids = append(ids, s.From)
		if s.Replicas > 0 {
			live = append(live, s)
		}
		wg.Go(func() { errs[i] = j.r.Park(ctx, s.From) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := j.r.Emptied(ctx, ids); err != nil {
		return err
	}
	if err := j.locals(ctx, false); err != nil {
		return err
	}
	for _, s := range live {
		j.show("Démarrage de " + s.As)
		if err := j.r.wake(ctx, s.To, s.Replicas, s.Published); err != nil {
			return explain(err)
		}
	}
	j.show("Contrôle des services dans Swarm")
	if err := j.steady(ctx, live); err != nil {
		return err
	}
	j.r.refreshProxies(ctx)
	if err := j.check(ctx); err != nil {
		return err
	}
	// Une adresse locale qui manque ne coupe aucun visiteur : le passage continue.
	if err := j.locals(ctx, true); err != nil {
		j.m.Problem = "Un port joignable depuis le serveur n'a pas pu être rouvert : " + err.Error() + " Ouvrez-le depuis la fiche du service."
	}
	return nil
}

// before note ce que chaque site répond par NPM avant la coupure.
func (j *raiseJob) before(ctx context.Context) {
	for _, p := range j.proxies {
		j.show("Contrôle des sites avant la bascule")
		a, err := j.r.NPM(ctx, p.Service, p.Token)
		if err != nil {
			slog.Warn("contrôler les sites de NPM", "erreur", err)
			continue
		}
		codes, err := a.Probe(ctx, p.Sites)
		if err != nil {
			slog.Warn("contrôler les sites de NPM", "erreur", err)
			continue
		}
		for i, s := range p.Sites {
			if i < len(codes) {
				j.m.Sites = append(j.m.Sites, core.MovedSite{Proxy: p.Service, Site: s, Before: codes[i], After: -1})
			}
		}
	}
}

// check redemande chaque site par NPM. Un site perdu ramène à Compose.
func (j *raiseJob) check(ctx context.Context) error {
	for _, p := range j.proxies {
		at := p.Service
		for _, s := range j.m.Services {
			if s.From == p.Service {
				at = s.To // NPM lui-même a changé de place
			}
		}
		for end := time.Now().Add(siteWait); ; {
			j.show("Contrôle des sites par NPM")
			lost, err := j.ask(ctx, at, p)
			if err == nil && len(lost) == 0 {
				break
			}
			if time.Now().After(end) {
				if err != nil {
					return core.Refusal("NPM ne répond plus : " + err.Error())
				}
				return core.Refusal("Ces sites ne répondent plus une fois dans Swarm : " + strings.Join(lost, ", ") + ".")
			}
			if err := pause(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func (j *raiseJob) ask(ctx context.Context, at string, p core.MoveProxy) (lost []string, err error) {
	a, err := j.r.NPM(ctx, at, p.Token)
	if err != nil {
		return nil, err
	}
	codes, err := a.Probe(ctx, p.Sites)
	if err != nil {
		return nil, err
	}
	for i, s := range p.Sites {
		k := slices.IndexFunc(j.m.Sites, func(x core.MovedSite) bool { return x.Proxy == p.Service && x.Site == s })
		if k < 0 || i >= len(codes) {
			continue
		}
		if j.m.Sites[k].After = codes[i]; j.m.Sites[k].Lost() {
			lost = append(lost, s.Name+s.Path)
		}
	}
	return lost, nil
}

// locals ferme les accès locaux de Compose, ou les rouvre pour Swarm.
func (j *raiseJob) locals(ctx context.Context, open bool) error {
	var errs []error
	for _, s := range j.m.Services {
		for _, l := range s.Locals {
			var err error
			if open {
				j.show("Ouverture de l'accès local " + strconv.Itoa(l.Port))
				err = j.r.OpenLocal(ctx, core.LocalOrder{Service: s.To, Target: l.Target, Port: l.Port})
			} else if l.Relay {
				err = j.r.CloseLocal(ctx, l.Port)
			}
			if err != nil && !errors.Is(err, core.ErrNotFound) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// steady attend que tout tourne, et continue de tourner un moment.
func (j *raiseJob) steady(ctx context.Context, list []core.MoveService) error {
	ctx, cancel := context.WithTimeout(ctx, raiseWait)
	defer cancel()
	since := time.Time{}
	for {
		services, err := j.r.docker.ServiceList(ctx, client.ServiceListOptions{Status: true})
		if err != nil {
			return err
		}
		late := ""
		for _, s := range list {
			i := slices.IndexFunc(services.Items, func(x swarm.Service) bool { return x.ID == s.To })
			if i < 0 {
				return core.Refusal(s.As + " a disparu de Swarm.")
			}
			if st := services.Items[i].ServiceStatus; st == nil || int(st.RunningTasks) < s.Replicas {
				late = s.As
			}
			tasks, err := j.r.docker.TaskList(ctx, client.TaskListOptions{Filters: client.Filters{}.Add("service", s.To)})
			if err != nil {
				return err
			}
			if n, why := stumbles(tasks.Items); n >= tooMany*s.Replicas {
				return core.Refusal(s.As + " ne tient pas dans Swarm : " + cmp.Or(why, "il s'arrête à chaque démarrage") + ".")
			}
		}
		switch {
		case late != "":
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) > steadyFor:
			return nil
		}
		if err := pause(ctx); err != nil {
			return core.Refusal(cmp.Or(late, "Un service") + " n'a pas démarré à temps dans Swarm.")
		}
	}
}

// stumbles compte les démarrages ratés et donne la dernière raison.
func stumbles(tasks []swarm.Task) (int, string) {
	n := 0
	for _, t := range tasks {
		if t.Status.State == swarm.TaskStateFailed || t.Status.State == swarm.TaskStateRejected {
			n++
		}
	}
	return n, strings.TrimSuffix(lastFailure(tasks), ".")
}

// refreshProxies fait relire leurs adresses aux NPM : une page à chemin
// particulier garde sinon l'ancienne jusqu'à son prochain réglage.
func (r *Reader) refreshProxies(ctx context.Context) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return
	}
	for _, c := range list.Items {
		if !r.isNPM(ctx, c) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if _, err := r.npmRun(c.ID)(ctx, `require("child_process").execSync("nginx -s reload",{stdio:"ignore"});console.log("ok")`, nil); err != nil {
			slog.Warn("faire relire ses adresses à NPM", "erreur", err)
		}
		cancel()
	}
}

// fall retire ce qui a été créé dans Swarm et rend la main à Compose. Les
// données sont les mêmes des deux côtés : rien n'est à ramener.
func (j *raiseJob) fall(ctx context.Context) error {
	j.show("Arrêt des services dans Swarm")
	if err := j.dropCopies(ctx); err != nil {
		return err
	}
	j.show("Redémarrage des services dans Compose")
	ids := []string{}
	for _, s := range j.r.InOrder(ctx, j.m.Services) {
		if s.Replicas == 0 {
			continue
		}
		ids = append(ids, s.From)
		if err := j.r.Unpark(ctx, s); err != nil {
			return err
		}
	}
	if err := j.r.Serving(ctx, ids); err != nil {
		return err
	}
	for _, s := range j.m.Services {
		for _, l := range s.Locals {
			if l.Relay {
				if err := j.r.OpenLocal(ctx, core.LocalOrder{Service: s.From, Target: l.Target, Port: l.Port}); err != nil {
					slog.Warn("rouvrir un accès local", "port", l.Port, "erreur", err)
				}
			}
		}
	}
	j.r.refreshProxies(ctx)
	return j.dropNetworks(ctx)
}

func (j *raiseJob) dropCopies(ctx context.Context) error {
	for _, s := range j.m.Services {
		for _, l := range s.Locals {
			// Un relais de Swarm porte le nom du service Swarm, qui peut être le même.
			if err := j.r.dropSwarmLocal(ctx, l.Port); err != nil {
				return err
			}
		}
	}
	copies := []string{}
	for _, s := range j.m.Services {
		if s.To == "" {
			continue
		}
		copies = append(copies, s.To)
		if _, err := j.r.docker.ServiceRemove(ctx, s.To, client.ServiceRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
		if c, ok := j.r.memory.get(recordKey(s.As, false)); ok {
			if err := j.r.memory.purge(ctx, c); err != nil {
				slog.Warn("oublier une copie", "service", s.As, "erreur", err)
			}
		}
	}
	return j.r.Emptied(ctx, copies)
}

func (r *Reader) dropSwarmLocal(ctx context.Context, port int) error {
	_, err := r.docker.ServiceRemove(ctx, localPrefix+strconv.Itoa(port), client.ServiceRemoveOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (j *raiseJob) dropNetworks(ctx context.Context) error {
	for _, name := range j.m.Networks {
		res, err := j.r.docker.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		net := res.Network.Network
		if net.Scope != "swarm" || net.Labels[labelStack] != j.m.Space {
			continue
		}
		list, err := j.r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
		if err != nil {
			return err
		}
		for _, c := range list.Items {
			if c.Labels[labelService] != "" || !on(c, net) {
				continue
			}
			if err := j.r.disconnect(ctx, net, []container.Summary{c}); err != nil {
				return err
			}
			if c.Labels[labelComposed] != "" {
				j.r.rememberNetwork([]container.Summary{c}, net.Name, nil, false)
			}
		}
		for end := time.Now().Add(30 * time.Second); ; {
			_, err := j.r.docker.NetworkRemove(ctx, net.ID, client.NetworkRemoveOptions{})
			if err == nil || errdefs.IsNotFound(err) {
				break
			}
			if time.Now().After(end) {
				// Un autre service l'utilise depuis : il lui reste.
				slog.Warn("retirer un réseau", "réseau", name, "erreur", err)
				break
			}
			time.Sleep(time.Second)
		}
	}
	return nil
}

// undo rend la main à Compose après un échec, et garde la raison à l'écran.
func (j *raiseJob) undo(ctx context.Context, reason string) error {
	j.m.Problem, reason = "", strings.TrimRight(reason, ". ")+"."
	if err := j.fall(ctx); err != nil {
		j.m.Problem = reason + " Le retour à Compose a échoué aussi : " + err.Error()
		return errors.Join(err, j.save(ctx, core.MoveSwitching))
	}
	j.lose(reason + " Compose a repris, rien n'est perdu.")
	return j.forget(ctx)
}

func (j *raiseJob) lose(reason string) {
	j.r.raise.mu.Lock()
	defer j.r.raise.mu.Unlock()
	m := j.m
	m.Problem, m.Busy, m.Step, m.State = reason, false, "", core.MoveEnding
	j.r.raise.lost = &m
}

// Raising dit si un passage est de ceux-là.
func (r *Reader) Raising(ctx context.Context, id string) bool {
	return slices.ContainsFunc(r.raises(ctx, "", nil), func(m core.Move) bool { return m.ID == id })
}

func (r *Reader) StepRaise(ctx context.Context, o core.MoveStep) error {
	list := r.raises(ctx, "", nil)
	i := slices.IndexFunc(list, func(m core.Move) bool { return m.ID == o.ID })
	if i < 0 {
		return core.ErrNotFound
	}
	m := list[i]
	nothing := func(context.Context, *raiseJob) error { return nil }
	switch {
	case m.Busy:
		return errRaising
	case o.Action == core.MoveDrop && m.State == core.MoveEnding:
		r.raise.mu.Lock()
		r.raise.lost = nil
		r.raise.mu.Unlock()
		go r.ringRaise()
		return nil
	case o.Action == core.MoveReturn && (m.State == core.MoveLive || m.State == core.MoveSwitching):
		return r.workRaise(m, func(ctx context.Context, j *raiseJob) error {
			j.m.Problem = ""
			return j.save(ctx, core.MoveReturning)
		}, func(ctx context.Context, j *raiseJob) error {
			err := j.fall(ctx)
			if err == nil {
				return j.forget(ctx)
			}
			j.m.Problem = "Compose n'a pas pu reprendre : " + err.Error()
			return errors.Join(err, j.save(ctx, core.MoveSwitching))
		})
	case o.Action == core.MoveFinish && m.State == core.MoveLive:
		return r.workRaise(m, nothing, func(ctx context.Context, j *raiseJob) error { return j.finish(ctx) })
	}
	return core.Refusal("Cette étape n'est plus possible. Rechargez la page.")
}

// finish retire les anciens conteneurs et les réseaux du projet restés vides. Les
// volumes servent toujours : aucun n'est touché.
func (j *raiseJob) finish(ctx context.Context) error {
	j.r.ops.Lock()
	defer j.r.ops.Unlock()
	all, err := j.r.composeContainers(ctx)
	projects := []string{}
	for _, s := range j.m.Services {
		if err != nil {
			break
		}
		j.show("Retrait de " + s.Name + " de Compose")
		if list := all[s.From]; list != nil {
			projects = core.AddOnce(projects, list[0].Labels[labelProject])
			err = j.r.runCompose(ctx, list, core.ServiceOrder{Action: core.ActionRemove})
		}
	}
	if err != nil {
		j.m.Problem = err.Error()
		return errors.Join(err, j.save(ctx, core.MoveLive))
	}
	for _, p := range projects {
		j.r.dropEmpty(ctx, p)
	}
	return j.forget(ctx)
}

// dropEmpty retire les réseaux d'un projet Compose dont il ne reste aucun conteneur.
func (r *Reader) dropEmpty(ctx context.Context, project string) {
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("label", labelProject+"="+project)})
	if err != nil {
		return
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return
	}
	for _, n := range networks.Items {
		net := network.Network{ID: n.ID, Name: n.Name}
		if n.Scope == "swarm" || slices.ContainsFunc(list.Items, func(c container.Summary) bool { return on(c, net) }) {
			continue
		}
		if _, err := r.docker.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err != nil {
			slog.Warn("retirer un réseau vide", "réseau", n.Name, "erreur", err)
		}
	}
}

// mendRaise reprend un passage que l'arrêt de l'agent a coupé.
func (r *Reader) mendRaise(ctx context.Context) {
	list, err := r.savedRaises(ctx)
	if err != nil {
		return // ce serveur ne dirige pas Swarm
	}
	for _, m := range list {
		if m.State == core.MoveLive || m.State == core.MoveSwitching && m.Problem != "" {
			continue // une décision est attendue
		}
		err := r.workRaise(m, func(context.Context, *raiseJob) error { return nil }, func(ctx context.Context, j *raiseJob) error {
			return j.undo(ctx, "Le passage a été interrompu par l'arrêt de Nexora.")
		})
		if err != nil {
			slog.Error("reprendre un passage interrompu", "erreur", err)
		}
		return
	}
}
