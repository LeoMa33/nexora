// Package state garde en mémoire la dernière vue connue de l'infrastructure
// et prévient les écrans ouverts quand elle change.
package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/traffic"
)

const (
	clusterEvery = 10 * time.Second
	reportEvery  = 5 * time.Second
	discover     = 15 * time.Second
	history      = 180 // 15 minutes, une mesure toutes les 5 secondes
)

// View est ce que l'interface affiche. Online vaut false quand plus aucun
// manager ne répond : le reste décrit alors le dernier état connu.
type View struct {
	Ready         bool                `json:"ready"`
	Online        bool                `json:"online"`
	SeenAt        time.Time           `json:"seenAt"`
	Problem       string              `json:"problem"`
	Orchestrators []core.Orchestrator `json:"orchestrators"`
	Nodes         []core.Node         `json:"nodes"`
	Services      []core.Service      `json:"services"`
	// Tasks liste les travaux qui démarrent, finissent, puis s'arrêtent.
	Tasks      []core.Service   `json:"tasks"`
	Networks   []core.Network   `json:"networks"`
	Volumes    []core.Volume    `json:"volumes"`
	Secrets    []core.Sealed    `json:"secrets"`
	Configs    []core.Sealed    `json:"configs"`
	Links      []core.Link      `json:"links"`
	Missed     []core.Link      `json:"missed"`
	Containers []core.Container `json:"containers"`
	// Absent liste les services disparus que Nexora sait recréer.
	Absent []core.Absent `json:"absent"`
	// Agents liste les serveurs dont l'agent répond.
	Agents []string `json:"agents"`
	// Works liste les changements de réseau en cours ou qui viennent de finir.
	Works []core.LinkWork `json:"works"`
	// Locals liste les services ouverts sur 127.0.0.1 du serveur.
	Locals []core.Local `json:"locals"`
	// Doors liste les adresses fixes des services Kubernetes, et Passages les
	// services de Docker qui ont un nom dans Kubernetes.
	Doors    []core.KubeDoor `json:"doors"`
	Passages []core.Passage  `json:"passages"`
	// Moves liste les passages d'un orchestrateur à l'autre.
	Moves []core.Move `json:"moves"`
	// Sites liste les domaines auxquels Kubernetes répond lui-même.
	Sites []core.KubeSpot `json:"sites"`
	// Joined est vrai si Docker et Kubernetes peuvent se joindre.
	Joined bool `json:"joined"`
}

// Metrics est la consommation la plus récente.
type Metrics struct {
	At       time.Time                 `json:"at"`
	Nodes    map[string]core.HostUsage `json:"nodes"`
	Services map[string]core.Usage     `json:"services"`
}

type Point struct {
	At time.Time `json:"at"`
	core.Usage
}

// Peer est un agent joignable.
type Peer interface {
	core.ClusterReader
	core.TaskKeeper
	core.GitReader
	core.Beater
	core.SecretWriter
	core.ConfigKeeper
	core.Operator
	core.Builder
	core.Keeper
	core.Writer
	core.Importer
	core.DomainKeeper
	core.Trier
	core.VaultKeeper
	core.LocalKeeper
	core.Bridger
	core.FirewallKeeper
	core.ClusterKeeper
	core.Cleaner
	core.ShelfKeeper
	core.Scanner
	core.Sweeper
	core.KubeKeeper
	core.Mover
	core.Clerk
	core.Messenger
	core.ShellKeeper
	core.EngineKeeper
	core.Observer
	core.NetGuard
	Close()
}

type peer struct {
	Peer
	addr   string
	cancel context.CancelFunc
	report *core.NodeReport
}

type Store struct {
	lookup func(context.Context) ([]string, error)
	dial   func(addr string) Peer

	mu       sync.Mutex
	peers    map[string]*peer
	manager  *peer
	view     View
	metrics  Metrics
	points   map[string][]Point
	subs     map[chan Event]struct{}
	lastView []byte
	kick     chan struct{}
	again    chan struct{}

	kube      kube
	directory []core.LinkSource
	relays    []core.Local      // ouverts à Kubernetes
	routes    []core.Route      // redirections lues dans les NPM
	npm       map[string]string // accès temporaire à chaque NPM, jamais écrit sur disque
	book      *traffic.Book
	trials    sync.Mutex           // un changement de part à la fois
	noted     map[string]time.Time // dernier changement de chaque essai
	stuck     map[string]string    // ce qui bloque un essai, par service
	observe   chan struct{}        // la mesure vient de démarrer ou de s'arrêter
}

// Event est envoyé aux écrans ouverts. Name vaut « view », « metrics » ou « traffic ».
type Event struct {
	Name string
	Data []byte
}

func New(lookup func(context.Context) ([]string, error), dial func(string) Peer) *Store {
	s := &Store{
		lookup: lookup, dial: dial, peers: map[string]*peer{}, points: map[string][]Point{},
		subs: map[chan Event]struct{}{}, kick: make(chan struct{}, 1), again: make(chan struct{}, 1), npm: map[string]string{},
		book: traffic.New(), stuck: map[string]string{}, noted: map[string]time.Time{}, observe: make(chan struct{}, 1),
	}
	s.view = View{
		Problem:       "Connexion à l'agent en cours.",
		Orchestrators: []core.Orchestrator{}, Nodes: []core.Node{}, Services: []core.Service{}, Tasks: []core.Service{},
		Networks: []core.Network{}, Volumes: []core.Volume{}, Secrets: []core.Sealed{}, Configs: []core.Sealed{},
		Links: []core.Link{}, Missed: []core.Link{}, Containers: []core.Container{}, Agents: []string{}, Absent: []core.Absent{},
		Works: []core.LinkWork{}, Locals: []core.Local{}, Doors: []core.KubeDoor{}, Passages: []core.Passage{}, Moves: []core.Move{}, Sites: []core.KubeSpot{},
	}
	s.metrics = Metrics{Nodes: map[string]core.HostUsage{}, Services: map[string]core.Usage{}}
	return s
}

// All réunit les services et les tâches : un volume, un secret ou une image
// sert autant aux uns qu'aux autres.
func (v View) All() []core.Service { return slices.Concat(v.Services, v.Tasks) }

func (s *Store) View() View       { s.mu.Lock(); defer s.mu.Unlock(); return s.view }
func (s *Store) Metrics() Metrics { s.mu.Lock(); defer s.mu.Unlock(); return s.metrics }

func (s *Store) History(service string) []Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Point{}, s.points[service]...)
}

// Logs suit les logs d'un service à travers le manager actuel.
func (s *Store) Logs(ctx context.Context, id string, opts core.LogOptions, emit func(core.LogLine) error) error {
	m, err := s.owner(id)
	if err != nil {
		return err
	}
	return m.Logs(ctx, id, opts, emit)
}

// OpenShell s'adresse à l'agent du serveur où tourne la réplique : seul lui
// voit son conteneur.
func (s *Store) OpenShell(ctx context.Context, id, replica string, size core.TermSize) (core.Shell, error) {
	view := s.View()
	i := slices.IndexFunc(view.Services, func(x core.Service) bool { return x.ID == id })
	if i < 0 {
		return nil, core.ErrNotFound
	}
	svc := view.Services[i]
	t := slices.IndexFunc(svc.Tasks, func(t core.ServiceTask) bool { return t.ID == replica })
	if t < 0 || svc.Tasks[t].State != "running" {
		return nil, core.Refusal("Cette réplique ne tourne plus. Choisissez-en une autre.")
	}
	p, err := s.owner(id)
	if err != nil {
		return nil, err
	}
	if svc.Orchestrator == core.KindSwarm {
		if p, err = s.on(svc.Tasks[t].NodeID); err != nil {
			return nil, err
		}
	}
	return p.OpenShell(ctx, id, replica, size)
}

// owner trouve l'agent qui connaît un service. Un projet Compose n'existe que
// sur son serveur, un service Swarm se lit depuis un manager.
func (s *Store) owner(id string) (*peer, error) {
	same := func(x core.Service) bool { return x.ID == id }
	s.mu.Lock()
	for _, p := range s.peers {
		if p.report != nil && slices.ContainsFunc(p.report.Compose.Services, same) {
			s.mu.Unlock()
			return p, nil
		}
		if p.report != nil && p.report.Kube != nil && p.report.Kube.Linked && slices.ContainsFunc(p.report.Kube.Services, same) {
			s.mu.Unlock()
			return p, nil
		}
	}
	lost := s.kube.last != nil && slices.ContainsFunc(s.kube.last.Services, same)
	s.mu.Unlock()
	if lost {
		return nil, core.Refusal("Le cluster Kubernetes ne répond pas. Rien n'a été modifié.")
	}
	return s.leader()
}

// Vault trouve l'agent qui garde les sauvegardes d'un serveur.
func (s *Store) Vault(node string) (core.VaultKeeper, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if p.report != nil && p.report.NodeID == node {
			return p, nil
		}
	}
	return nil, core.Refusal("L'agent de ce serveur ne répond pas.")
}

func (s *Store) leader() (*peer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manager == nil {
		return nil, core.Refusal("L'agent ne répond pas. Rien n'a été modifié.")
	}
	return s.manager, nil
}

// ReplaceSecret enregistre une valeur. Elle ne fait que passer : ni le serveur
// ni ses logs n'en gardent trace.
func (s *Store) ReplaceSecret(ctx context.Context, id, key string, value []byte, services []string) (core.SecretChange, error) {
	m, err := s.keeper(id)
	if err != nil {
		return core.SecretChange{}, err
	}
	defer s.refreshSoon()
	return m.ReplaceSecret(ctx, id, key, value, services)
}

func (s *Store) ApplySecret(ctx context.Context, id string, services []string) (core.SecretChange, error) {
	m, err := s.keeper(id)
	if err != nil {
		return core.SecretChange{}, err
	}
	defer s.refreshSoon()
	return m.ApplySecret(ctx, id, services)
}

func (s *Store) isCompose(id string) bool {
	return slices.ContainsFunc(s.View().Services, func(x core.Service) bool { return x.ID == id && x.Orchestrator == core.KindCompose })
}

// DeleteNetwork s'adresse au serveur du réseau, ou au manager pour un réseau Swarm.
func (s *Store) DeleteNetwork(ctx context.Context, id string) error {
	m, err := s.leader()
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, p := range s.peers {
		if p.report != nil && slices.ContainsFunc(p.report.Compose.Networks, func(n core.Network) bool { return n.ID == id }) {
			m = p
		}
	}
	s.mu.Unlock()
	defer s.refreshSoon()
	return m.DeleteNetwork(ctx, id)
}

func (s *Store) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	p, err := s.owner(id)
	if err != nil {
		return err
	}
	if done, err := s.guardTrial(ctx, id, o); done || err != nil {
		return err
	}
	defer s.refreshSoon()
	if o.Action != core.ActionRemove || len(o.Volumes) == 0 {
		return p.RunService(ctx, id, o)
	}
	view := s.View()
	if err := droppable(view.All(), id, o.Volumes); err != nil {
		return err
	}
	// Une suppression commencée va au bout, même si le navigateur se ferme.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if err := p.RunService(ctx, id, o); err != nil {
		return err
	}
	kept := []string{}
	for _, name := range o.Volumes {
		for _, v := range view.Volumes {
			if v.Name != name {
				continue
			}
			if err := s.dropVolume(ctx, v); err != nil {
				kept = append(kept, name+" ("+err.Error()+")")
			}
		}
	}
	if len(kept) > 0 {
		return core.Refusal("Le service est supprimé, mais ces volumes sont restés : " + strings.Join(kept, ", "))
	}
	return nil
}

func (s *Store) dropVolume(ctx context.Context, v core.Volume) error {
	p, err := s.bearer(v.Kube, v.NodeID)
	if err != nil {
		return err
	}
	return p.DropVolume(ctx, v.Name)
}

// bearer rend l'agent du serveur qui porte un volume.
func (s *Store) bearer(kube bool, node string) (*peer, error) {
	if kube {
		return s.gated()
	}
	for _, p := range s.list() {
		s.mu.Lock()
		here := p.report != nil && p.report.NodeID == node
		s.mu.Unlock()
		if here {
			return p, nil
		}
	}
	return nil, core.Refusal("Son serveur ne répond pas.")
}

func (s *Store) CreateVolume(ctx context.Context, o core.VolumeOrder) error {
	p, err := s.bearer(o.Kube, o.NodeID)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.CreateVolume(ctx, o)
}

// DropVolume supprime un volume dont aucun service ne se sert, même arrêté.
func (s *Store) DropVolume(ctx context.Context, node, name string) error {
	view := s.View()
	i := slices.IndexFunc(view.Volumes, func(v core.Volume) bool { return v.Name == name && v.NodeID == node })
	if i < 0 {
		return core.ErrNotFound
	}
	for _, x := range view.All() {
		if slices.ContainsFunc(x.Mounts, func(m core.Mount) bool { return m.Type == "volume" && m.Source == name }) {
			return core.Refusal("Le volume " + name + " sert à " + x.Name + ".")
		}
	}
	defer s.refreshSoon()
	return s.dropVolume(ctx, view.Volumes[i])
}

// droppable refuse de supprimer un volume étranger au service, ou dont un autre
// service a besoin, même arrêté.
func droppable(services []core.Service, id string, volumes []string) error {
	uses := func(s core.Service, name string) bool {
		return slices.ContainsFunc(s.Mounts, func(m core.Mount) bool { return m.Type == "volume" && m.Source == name })
	}
	for _, name := range volumes {
		mine := false
		for _, s := range services {
			switch {
			case !uses(s, name):
			case s.ID == id:
				mine = true
			default:
				return core.Refusal("Le volume " + name + " sert aussi à " + s.Name + ". Rien n'a été supprimé.")
			}
		}
		if !mine {
			return core.Refusal("Le volume " + name + " n'est pas à ce service. Rien n'a été supprimé.")
		}
	}
	return nil
}

// Draft lit les réglages d'un service.
func (s *Store) Draft(ctx context.Context, id string) (core.Draft, error) {
	m, err := s.owner(id)
	if err != nil {
		return core.Draft{}, err
	}
	return m.Draft(ctx, id)
}

func (s *Store) SaveTask(ctx context.Context, id string, o core.TaskOrder) (core.Created, error) {
	p, err := s.leader()
	if o.Kube {
		p, err = s.gated()
	}
	if err != nil {
		return core.Created{}, err
	}
	defer s.refreshSoon()
	return p.SaveTask(ctx, id, o)
}

func (s *Store) TurnTask(ctx context.Context, id string, t core.TaskTurn) error {
	p, err := s.owner(id)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.TurnTask(ctx, id, t)
}

func (s *Store) CreateService(ctx context.Context, o core.DraftOrder) (core.Created, error) {
	m, err := s.home(o.Draft.Orchestrator)
	if err == nil {
		err = s.openable(ctx, o.Draft)
	}
	if err != nil {
		return core.Created{}, err
	}
	defer s.refreshSoon()
	return m.CreateService(ctx, o)
}

func (s *Store) Beat(ctx context.Context, b core.Beat) (core.Beaten, error) {
	p, err := s.leader()
	if err != nil {
		return core.Beaten{}, err
	}
	return p.Beat(ctx, b)
}

func (s *Store) AskGit(ctx context.Context, q []core.GitQuery) ([]core.GitAnswer, error) {
	p, err := s.leader()
	if err != nil {
		return nil, err
	}
	return p.AskGit(ctx, q)
}

func (s *Store) UpdateService(ctx context.Context, id string, o core.DraftOrder) error {
	m, err := s.owner(id)
	if err != nil {
		return err
	}
	if err := s.openable(ctx, o.Draft); err != nil {
		return err
	}
	defer s.refreshSoon()
	return m.UpdateService(ctx, id, o)
}

func (s *Store) PreviewFile(ctx context.Context, id string, d core.Draft) (core.FilePreview, error) {
	m, err := s.owner(id)
	if err != nil {
		return core.FilePreview{}, err
	}
	return m.PreviewFile(ctx, id, d)
}

func (s *Store) CreateSecret(ctx context.Context, o core.SealedOrder) (core.Created, error) {
	kind := core.KindSwarm
	if o.Kube {
		kind = core.KindKubernetes
	}
	m, err := s.home(kind)
	if err != nil {
		return core.Created{}, err
	}
	defer s.refreshSoon()
	return m.CreateSecret(ctx, o)
}

func (s *Store) ImageVersions(ctx context.Context, q core.ImageQuery) (core.Versions, error) {
	m, err := s.leader()
	if err != nil {
		return core.Versions{}, err
	}
	return m.ImageVersions(ctx, q)
}

func (s *Store) AskShelf(ctx context.Context, q core.ShelfQuery) (core.ShelfAnswer, error) {
	m, err := s.leader()
	if err != nil {
		return core.ShelfAnswer{}, err
	}
	return m.AskShelf(ctx, q)
}

// Scan cherche les failles d'une image sur le serveur qui la fait tourner.
func (s *Store) Scan(ctx context.Context, node string, o core.ScanOrder) (core.Scan, error) {
	m, err := s.holder(node)
	if err != nil {
		return core.Scan{}, err
	}
	return m.Scan(ctx, o)
}

func (s *Store) SweepRegistry(ctx context.Context, id string, o core.SweepOrder) (core.Sweep, error) {
	m, err := s.owner(id)
	if err != nil {
		return core.Sweep{}, err
	}
	defer s.refreshSoon()
	return m.SweepRegistry(ctx, id, o)
}

func (s *Store) EndScans(ctx context.Context, node string) error {
	m, err := s.holder(node)
	if err != nil {
		return err
	}
	return m.EndScans(ctx)
}

func (s *Store) holder(node string) (*peer, error) {
	if node == "" {
		return s.leader()
	}
	return s.on(node)
}

func (s *Store) Post(ctx context.Context, p core.Post) (core.Posted, error) {
	m, err := s.leader()
	if err != nil {
		return core.Posted{}, err
	}
	return m.Post(ctx, p)
}

func (s *Store) Restore(ctx context.Context, id string, o core.RestoreOrder) error {
	p, err := s.owner(id)
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return p.Restore(ctx, id, o)
}

func (s *Store) Recreate(ctx context.Context, name string, auth *core.RegistryAuth) (core.Created, error) {
	m, err := s.leader()
	if err != nil {
		return core.Created{}, err
	}
	defer s.refreshSoon()
	return m.Recreate(ctx, name, auth)
}

func (s *Store) Forget(ctx context.Context, name string) error {
	m, err := s.leader()
	if err != nil {
		return err
	}
	defer s.refreshSoon()
	return m.Forget(ctx, name)
}

func (s *Store) StackFile(ctx context.Context, stack string) (core.StackFile, error) {
	m, err := s.leader()
	if err != nil {
		return core.StackFile{}, err
	}
	return m.StackFile(ctx, stack)
}

func (s *Store) Definition(ctx context.Context, id string) (core.Definition, error) {
	m, err := s.leader()
	if err != nil {
		return core.Definition{}, err
	}
	return m.Definition(ctx, id)
}

func (s *Store) Redefine(ctx context.Context, id string, o core.DefinitionOrder) (core.DefinitionPlan, error) {
	m, err := s.leader()
	if err != nil {
		return core.DefinitionPlan{}, err
	}
	if o.Apply {
		defer s.refreshSoon()
	}
	return m.Redefine(ctx, id, o)
}

// importer rend l'agent de l'orchestrateur choisi.
func (s *Store) importer(o *core.ImportOrder) (*peer, error) {
	if o.Orchestrator != core.KindKubernetes {
		return s.leader()
	}
	k, _ := s.Kube()
	o.Near = joined(k)
	return s.gated()
}

func (s *Store) PlanImport(ctx context.Context, o core.ImportOrder) (core.ImportPlan, error) {
	m, err := s.importer(&o)
	if err != nil {
		return core.ImportPlan{}, err
	}
	return m.PlanImport(ctx, o)
}

func (s *Store) Import(ctx context.Context, o core.ImportOrder) (core.ImportResult, error) {
	m, err := s.importer(&o)
	if err != nil {
		return core.ImportResult{}, err
	}
	defer s.refreshSoon()
	return m.Import(ctx, o)
}

// Subscribe renvoie les événements à venir, précédés de l'état actuel.
func (s *Store) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 16)
	s.mu.Lock()
	defer s.mu.Unlock()
	view, _ := json.Marshal(s.view)
	metrics, _ := json.Marshal(s.metrics)
	ch <- Event{"view", view}
	ch <- Event{"metrics", metrics}
	live, _ := json.Marshal(s.book.Live(time.Now()))
	ch <- Event{"traffic", live}
	s.subs[ch] = struct{}{}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// publish coupe les écrans trop lents : ils se reconnectent et reçoivent
// l'état complet, plutôt que de rater un changement. Appelé avec mu verrouillé.
func (s *Store) publish(e Event) {
	for ch := range s.subs {
		select {
		case ch <- e:
		default:
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// lookAgain relit aussi les mesures, où se trouve l'avancement d'un passage.
func (s *Store) lookAgain() {
	select {
	case s.again <- struct{}{}:
	default:
	}
}

func (s *Store) refreshSoon() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Store) Run(ctx context.Context) {
	cluster, report, find := time.NewTicker(clusterEvery), time.NewTicker(reportEvery), time.NewTicker(discover)
	defer cluster.Stop()
	defer report.Stop()
	defer find.Stop()
	go s.watchTrials(ctx)
	s.findPeers(ctx)
	s.collectReports(ctx)
	s.collectCluster(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-find.C:
			s.findPeers(ctx)
		case <-report.C:
			changed := s.collectReports(ctx)
			// Sans agent, chercher plus souvent pour reprendre vite.
			if s.View().Online {
				if changed {
					s.collectCluster(ctx)
				}
				continue
			}
			s.findPeers(ctx)
			s.collectCluster(ctx)
		case <-cluster.C:
			s.collectCluster(ctx)
		case <-s.kick:
			s.collectCluster(ctx)
		case <-s.again:
			s.collectReports(ctx)
			s.collectCluster(ctx)
		}
	}
}

func (s *Store) findPeers(ctx context.Context) {
	ctx2, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := s.lookup(ctx2)
	if err != nil {
		slog.Warn("recherche des agents", "erreur", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for addr, p := range s.peers {
		if !slices.Contains(addrs, addr) {
			p.cancel()
			p.Close()
			delete(s.peers, addr)
			if s.manager == p {
				s.manager = nil
			}
		}
	}
	for _, addr := range addrs {
		if s.peers[addr] != nil {
			continue
		}
		pctx, stop := context.WithCancel(ctx)
		p := &peer{Peer: s.dial(addr), addr: addr, cancel: stop}
		s.peers[addr] = p
		go s.follow(pctx, p)
		go s.watchTraffic(pctx, p)
	}
}

func (s *Store) follow(ctx context.Context, p *peer) {
	for ctx.Err() == nil {
		_ = p.Watch(ctx, s.refreshSoon)
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Store) list() []*peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.SortedFunc(maps.Values(s.peers), func(a, b *peer) int { return cmp.Compare(a.addr, b.addr) })
}

// collectReports dit si un projet Compose a changé depuis la dernière fois.
func (s *Store) collectReports(ctx context.Context) (changed bool) {
	peers := s.list()
	reports := make([]*core.NodeReport, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			r, err := p.Report(ctx)
			if err != nil {
				slog.Warn("mesures indisponibles", "agent", p.addr, "erreur", err)
				return
			}
			reports[i] = &r
		})
	}
	wg.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	next := Metrics{At: time.Now(), Nodes: map[string]core.HostUsage{}, Services: map[string]core.Usage{}}
	for i, r := range reports {
		if r == nil || peers[i].report == nil {
			changed = changed || r != peers[i].report
		} else {
			changed = changed || !reflect.DeepEqual(r.Compose, peers[i].report.Compose) || !reflect.DeepEqual(r.Locals, peers[i].report.Locals) || !reflect.DeepEqual(r.Routes, peers[i].report.Routes) || moved(r.Kube, peers[i].report.Kube)
		}
		peers[i].report = r
		if r == nil {
			continue
		}
		next.Nodes[r.NodeID] = r.Host
		for id, u := range r.Services {
			next.Services[id] = next.Services[id].Add(u)
		}
	}
	if len(next.Nodes) == 0 {
		return changed
	}
	s.metrics = next
	for id := range s.points {
		if _, ok := next.Services[id]; !ok {
			delete(s.points, id)
		}
	}
	for id, u := range next.Services {
		pts := append(s.points[id], Point{next.At, u})
		s.points[id] = pts[max(0, len(pts)-history):]
	}
	if data, err := json.Marshal(next); err == nil {
		s.publish(Event{"metrics", data})
	}
	return changed
}

func (s *Store) collectCluster(ctx context.Context) {
	var (
		cluster core.Cluster
		found   *peer
		problem = "Aucun agent ne répond."
	)
	for _, p := range s.list() {
		c, err := p.Cluster(ctx)
		if err == nil {
			cluster, found = c, p
			break
		}
		if errors.Is(err, core.ErrNotManager) {
			problem = "Aucun manager Swarm ne répond."
			continue
		}
		slog.Warn("lecture du cluster", "agent", p.addr, "erreur", err)
		// Le détail réseau reste dans les logs du serveur.
		var network *url.Error
		if errors.As(err, &network) {
			problem = "L'agent ne répond pas."
		} else {
			problem = err.Error()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.manager = found
	v := s.view
	v.Online = found != nil
	v.Problem = ""
	if found == nil {
		v.Problem = problem
	} else {
		v.Ready = true
		v.Orchestrators = []core.Orchestrator{cluster.Orchestrator}
		v.Nodes, v.Services, v.Networks = cluster.Nodes, cluster.Services, cluster.Networks
		v.Absent = cluster.Absent
		v.Secrets, v.Configs, v.Links, v.Missed = cluster.Secrets, cluster.Configs, cluster.Links, cluster.Missed
		composed, directory, routes := false, slices.Clone(cluster.Directory), []core.Route{}
		calls := slices.Clone(cluster.Calls)
		v.Volumes, v.Containers, v.Agents = []core.Volume{}, []core.Container{}, []string{}
		for _, p := range s.peers {
			if p.report != nil {
				v.Volumes = append(v.Volumes, p.report.Volumes...)
				v.Containers = append(v.Containers, p.report.Containers...)
				v.Agents = append(v.Agents, p.report.NodeID)
				v.Services = append(v.Services, p.report.Compose.Services...)
				v.Networks = append(v.Networks, p.report.Compose.Networks...)
				v.Links = append(v.Links, p.report.Compose.Links...)
				v.Missed = append(v.Missed, p.report.Compose.Missed...)
				directory = append(directory, p.report.Compose.Directory...)
				routes = append(routes, p.report.Routes...)
				calls = append(calls, p.report.Compose.Calls...)
				if k := p.report.Kube; k != nil {
					for _, r := range k.Routes {
						if r.OnHost { // les autres, l'agent les a déjà reconnues
							routes = append(routes, r)
						}
					}
				}
				composed = composed || len(p.report.Compose.Services) > 0
			}
		}
		v.Locals = slices.Clone(cluster.Locals)
		for _, p := range s.peers {
			if p.report != nil {
				v.Locals = mergeLocals(v.Locals, p.report.Locals)
			}
		}
		s.relays = slices.Clone(v.Locals)
		isRelay := func(l core.Local) bool { return l.Kube }
		s.relays = slices.DeleteFunc(s.relays, func(l core.Local) bool { return !isRelay(l) })
		v.Locals = slices.DeleteFunc(v.Locals, isRelay)
		v.Services = withLocals(v.Services, v.Locals)
		for _, p := range s.peers {
			if p.report != nil {
				v.Services = withCuts(v.Services, p.report.Cuts)
			}
		}
		if composed {
			v.Orchestrators = append(v.Orchestrators, core.Orchestrator{
				Kind: core.KindCompose, Name: "Docker Compose", Version: cluster.Orchestrator.Version,
				Capabilities: []core.Capability{core.CapLogs, core.CapMetrics, core.CapStacks, core.CapNetworks, core.CapVolumes},
			})
		}
		s.addKube(&v)
		s.directory = s.bridge(&v, directory, calls)
		slices.SortFunc(v.Services, func(a, b core.Service) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
		slices.SortFunc(v.Networks, func(a, b core.Network) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
		// La vue du cluster ignore les conteneurs Compose : un nom qu'elle croit
		// injoignable peut être celui de l'un d'eux.
		v.Missed = slices.DeleteFunc(append([]core.Link{}, v.Missed...), func(m core.Link) bool {
			return slices.ContainsFunc(v.Links, func(l core.Link) bool { return l.From == m.From && l.Via == m.Via })
		})
		for i, x := range v.Services {
			if x.Trial != nil {
				t := *x.Trial
				t.Problem = s.stuck[x.ID]
				v.Services[i].Trial = &t
			}
		}
		s.routes = routes
		v.Links, v.Missed = core.AddRoutes(v.Links, v.Missed, routes, s.directory, v.Services)
		v.Links = measured(v.Links, s.book.Links(), v.Services)
		v.Links, v.Missed = core.Filter(v.Links, v.Missed, v.Services, v.Doors)
		core.SortLinks(v.Links)
		core.SortLinks(v.Missed)
		for i, x := range v.Services {
			v.Services[i].Alone = alone(v, x)
		}
		slices.SortFunc(v.Volumes, func(a, b core.Volume) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.NodeID, b.NodeID))
		})
		slices.SortFunc(v.Containers, func(a, b core.Container) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.NodeID, b.NodeID))
		})
		slices.Sort(v.Agents)
		core.FillInternet(v.Services, v.Links, v.Sites)
		v.Tasks = []core.Service{}
		v.Services = slices.DeleteFunc(v.Services, func(x core.Service) bool {
			if x.Task != nil {
				v.Tasks = append(v.Tasks, x)
			}
			return x.Task != nil
		})
	}

	if found != nil {
		v.SeenAt = time.Now()
	}
	s.view = v
	s.show()
}
