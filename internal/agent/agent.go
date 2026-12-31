// Package agent expose une liste fermée d'opérations sur
// l'orchestrateur local. C'est le seul composant qui accède à Docker.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/term"
)

const (
	keepAlive = 15 * time.Second
	// Un déploiement produit une rafale d'événements : un seul signal suffit.
	debounce = 250 * time.Millisecond
	maxTail  = 5000
)

var validID = regexp.MustCompile(`^[a-z0-9]{10,64}$`)

// validReplica : une tâche Swarm, un conteneur Compose ou un pod.
var validReplica = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,252}$`)

const (
	smallOrder = 64 << 10
	bigOrder   = 4 << 20 // un service et ses nouveaux secrets
)

// maxSecret est la limite de Swarm.
const maxSecret = 500 << 10

// Cluster est l'orchestrateur vu par l'agent.
type Cluster interface {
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
}

type Agent struct {
	reader Cluster
	mu     sync.Mutex
	subs   map[chan struct{}]struct{}
}

func New(reader Cluster) *Agent {
	return &Agent{reader: reader, subs: map[chan struct{}]struct{}{}}
}

// Handler est la liste complète de ce que l'agent accepte. Toute autre
// demande est refusée.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/cluster", a.cluster)
	mux.HandleFunc("GET /v1/report", a.report)
	mux.HandleFunc("GET /v1/events", a.events)
	mux.HandleFunc("GET /v1/services/{id}/logs", a.logs)
	mux.HandleFunc("GET /v1/services/{id}/shell/{replica}", a.shell)
	mux.HandleFunc("POST /v1/secrets/{id}/replace", a.secret)
	mux.HandleFunc("POST /v1/secrets/{id}/apply", a.secret)
	mux.HandleFunc("GET /v1/configs/{id}", a.config)
	mux.HandleFunc("POST /v1/configs/{id}", a.setConfig)
	mux.HandleFunc("POST /v1/networks", a.network)
	mux.HandleFunc("GET /v1/networks/{id}/{way}/{service}", a.attachment)
	mux.HandleFunc("DELETE /v1/networks/{id}", a.dropNetwork)
	mux.HandleFunc("POST /v1/services/{id}/run", a.run)
	mux.HandleFunc("POST /v1/tasks", a.saveTask)
	mux.HandleFunc("PUT /v1/tasks/{id}", a.saveTask)
	mux.HandleFunc("POST /v1/tasks/{id}/{turn}", a.turnTask)
	mux.HandleFunc("POST /v1/volumes", a.newVolume)
	mux.HandleFunc("DELETE /v1/volumes/{name}", a.dropVolume)
	mux.HandleFunc("GET /v1/swarm", a.swarm)
	mux.HandleFunc("POST /v1/swarm/{action}", a.turnCluster)
	mux.HandleFunc("POST /v1/nodes/{id}", a.setNode)
	mux.HandleFunc("DELETE /v1/nodes/{id}", a.dropNode)
	mux.HandleFunc("GET /v1/waste", a.waste)
	mux.HandleFunc("POST /v1/waste", a.clean)
	mux.HandleFunc("GET /v1/engine", a.engine)
	mux.HandleFunc("POST /v1/engine", a.upgradeEngine)
	mux.HandleFunc("GET /v1/sensor", a.sensor)
	mux.HandleFunc("POST /v1/sensor/{way}", a.turnSensor)
	mux.HandleFunc("GET /v1/traffic", a.traffic)
	mux.HandleFunc("GET /v1/firewall", a.firewall)
	mux.HandleFunc("POST /v1/firewall/{action}", a.turnFirewall)
	mux.HandleFunc("POST /v1/locals", a.openLocal)
	mux.HandleFunc("PUT /v1/internet", a.internet)
	mux.HandleFunc("PUT /v1/callers", a.callers)
	mux.HandleFunc("DELETE /v1/locals/{port}", a.closeLocal)
	mux.HandleFunc("GET /v1/services/{id}/draft", a.draft)
	mux.HandleFunc("POST /v1/services/{id}/draft", a.update)
	mux.HandleFunc("POST /v1/services/{id}/preview", a.preview)
	mux.HandleFunc("POST /v1/services", a.create)
	mux.HandleFunc("POST /v1/secrets", a.newSecret)
	mux.HandleFunc("POST /v1/images/versions", a.versions)
	mux.HandleFunc("POST /v1/registry", a.shelf)
	mux.HandleFunc("POST /v1/scan", a.scan)
	mux.HandleFunc("POST /v1/services/{id}/sweep", a.sweep)
	mux.HandleFunc("GET /v1/kube/site", a.kubeSite)
	mux.HandleFunc("POST /v1/relays", a.openRelay)
	mux.HandleFunc("POST /v1/doors", a.addDoor)
	mux.HandleFunc("POST /v1/passages", a.addPassage)
	mux.HandleFunc("DELETE /v1/passages/{space}/{name}", a.dropPassage)
	mux.HandleFunc("PUT /v1/kube", a.linkKube)
	mux.HandleFunc("POST /v1/desk", a.desk)
	mux.HandleFunc("POST /v1/charts", a.charts)
	mux.HandleFunc("PUT /v1/kube/ports", a.kubePorts)
	mux.HandleFunc("DELETE /v1/kube", a.unlinkKube)
	mux.HandleFunc("POST /v1/kube/{action}", a.turnKube)
	mux.HandleFunc("POST /v1/moves/plan", a.planMove)
	mux.HandleFunc("POST /v1/moves", a.startMove)
	mux.HandleFunc("POST /v1/moves/step", a.stepMove)
	mux.HandleFunc("DELETE /v1/scan", a.endScans)
	mux.HandleFunc("POST /v1/services/{id}/restore", a.restore)
	mux.HandleFunc("POST /v1/absent/{name}", a.recreate)
	mux.HandleFunc("DELETE /v1/absent/{name}", a.forget)
	mux.HandleFunc("GET /v1/stacks/{name}/file", a.stackFile)
	mux.HandleFunc("GET /v1/services/{id}/definition", a.definition)
	mux.HandleFunc("POST /v1/services/{id}/definition", a.redefine)
	mux.HandleFunc("POST /v1/import/plan", a.plan)
	mux.HandleFunc("POST /v1/import", a.deploy)
	mux.HandleFunc("POST /v1/npm/{id}/login", a.npmLogin)
	mux.HandleFunc("POST /v1/npm/{id}/list", a.domains)
	mux.HandleFunc("POST /v1/npm/{id}/save", a.saveDomain)
	mux.HandleFunc("POST /v1/npm/{id}/split", a.splitDomain)
	mux.HandleFunc("POST /v1/services/{id}/trial", a.startTrial)
	mux.HandleFunc("POST /v1/services/{id}/trial/note", a.noteTrial)
	mux.HandleFunc("POST /v1/npm/{id}/drop/{domain}", a.dropDomain)
	mux.HandleFunc("POST /v1/npm/{id}/enable/{domain}", a.switchDomain)
	mux.HandleFunc("POST /v1/npm/{id}/disable/{domain}", a.switchDomain)
	mux.HandleFunc("POST /v1/vault/list", a.vault)
	mux.HandleFunc("POST /v1/vault/backup", a.backup)
	mux.HandleFunc("POST /v1/vault/restore", a.restoreVolume)
	mux.HandleFunc("GET /v1/vault/status", a.vaultStatus)
	mux.HandleFunc("POST /v1/discord", a.post)
	mux.HandleFunc("POST /v1/git", a.git)
	mux.HandleFunc("POST /v1/pulse", a.pulse)
	return mux
}

// Run suit les événements de l'orchestrateur et reprend après une coupure.
func (a *Agent) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := a.reader.Watch(ctx, a.notify); err != nil {
			slog.Warn("suivi interrompu", "erreur", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			a.notify()
		}
	}
}

func (a *Agent) notify() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for sub := range a.subs {
		select {
		case sub <- struct{}{}:
		default:
		}
	}
}

func (a *Agent) cluster(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Cluster(r.Context())
	respond(w, v, err)
}

func (a *Agent) report(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Report(r.Context())
	respond(w, v, err)
}

func (a *Agent) events(w http.ResponseWriter, r *http.Request) {
	sub := make(chan struct{}, 1)
	a.mu.Lock()
	a.subs[sub] = struct{}{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.subs, sub)
		a.mu.Unlock()
	}()

	send := lineSender(w)
	tick := time.NewTicker(keepAlive)
	defer tick.Stop()
	if send("ready") != nil {
		return
	}
	for {
		kind := "alive"
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		case <-sub:
			kind = "changed"
			select {
			case <-r.Context().Done():
				return
			case <-time.After(debounce):
			}
			select {
			case <-sub:
			default:
			}
		}
		if send(kind) != nil {
			return
		}
	}
}

func (a *Agent) logs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	tail, err := strconv.Atoi(r.URL.Query().Get("tail"))
	if err != nil || tail < 0 || tail > maxTail {
		tail = 200
	}
	opts := core.LogOptions{Tail: tail, Follow: r.URL.Query().Get("follow") == "1"}
	started := false
	send := lineSender(w)
	err = a.reader.Logs(r.Context(), id, opts, func(l core.LogLine) error {
		started = true
		return send(l)
	})
	if err != nil && !started {
		respond(w, nil, err)
	}
}

// shell ouvre un terminal, puis le garde ouvert tant que le serveur écoute.
func (a *Agent) shell(w http.ResponseWriter, r *http.Request) {
	id, replica := r.PathValue("id"), r.PathValue("replica")
	if !validID.MatchString(id) || !validReplica.MatchString(replica) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	cols, _ := strconv.ParseUint(r.URL.Query().Get("cols"), 10, 16)
	rows, _ := strconv.ParseUint(r.URL.Query().Get("rows"), 10, 16)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	sh, err := a.reader.OpenShell(ctx, id, replica, core.TermSize{Cols: uint16(cols), Rows: uint16(rows)}.Sound())
	cancel()
	if err != nil {
		respond(w, nil, err)
		return
	}
	ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		_ = sh.Close()
		return
	}
	term.Serve(r.Context(), ws, sh, func(time.Duration) string { return "" })
}

func (a *Agent) secret(w http.ResponseWriter, r *http.Request) {
	var in core.SecretOrder
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxSecret)).Decode(&in)
	id := r.PathValue("id")
	switch {
	case err != nil:
		respond(w, nil, core.Refusal("Demande illisible."))
		return
	case !validID.MatchString(id):
		respond(w, nil, core.ErrNotFound)
		return
	case slices.ContainsFunc(in.Services, func(s string) bool { return !validID.MatchString(s) }):
		respond(w, nil, core.Refusal("Service inconnu."))
		return
	}
	// Une demande commencée va au bout, même si le navigateur se ferme.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	if strings.HasSuffix(r.URL.Path, "/apply") {
		v, err := a.reader.ApplySecret(ctx, id, in.Services)
		respond(w, v, err)
		return
	}
	if len(in.Value) == 0 || len(in.Value) > maxSecret {
		respond(w, nil, core.Refusal("La valeur d'un secret doit faire entre 1 octet et 500 Kio."))
		return
	}
	v, err := a.reader.ReplaceSecret(ctx, id, in.Key, in.Value, in.Services)
	respond(w, v, err)
}

func (a *Agent) config(w http.ResponseWriter, r *http.Request) {
	if !validID.MatchString(r.PathValue("id")) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.ReadConfig(r.Context(), r.PathValue("id"), r.URL.Query().Get("key"))
	respond(w, v, err)
}

func (a *Agent) setConfig(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.ConfigOrder](w, r, bigOrder)
	defer cancel()
	switch {
	case !ok:
		return
	case !validID.MatchString(r.PathValue("id")):
		respond(w, nil, core.ErrNotFound)
		return
	case slices.ContainsFunc(in.Services, func(s string) bool { return !validID.MatchString(s) }):
		respond(w, nil, core.Refusal("Service inconnu."))
		return
	case in.Content != nil && len(*in.Content) > maxSecret:
		respond(w, nil, core.Refusal("Un fichier de configuration ne dépasse pas 500 Kio."))
		return
	}
	v, err := a.reader.WriteConfig(ctx, r.PathValue("id"), in)
	respond(w, v, err)
}

// order lit une demande de modification et lui donne le temps d'aller au bout,
// même si le navigateur se ferme.
func order[T any](w http.ResponseWriter, r *http.Request, limit int64) (T, context.Context, context.CancelFunc, bool) {
	return patient[T](w, r, limit, time.Minute)
}

func patient[T any](w http.ResponseWriter, r *http.Request, limit int64, wait time.Duration) (T, context.Context, context.CancelFunc, bool) {
	var in T
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), wait)
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&in); err != nil {
		respond(w, nil, core.Refusal("Demande illisible."))
		return in, ctx, cancel, false
	}
	return in, ctx, cancel, true
}

func (a *Agent) network(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.NetworkOrder](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	ids := slices.Clone(in.Remove)
	for _, m := range in.Add {
		ids = append(ids, m.Service)
	}
	if in.Create == "" {
		ids = append(ids, in.Network)
	}
	if slices.ContainsFunc(ids, func(s string) bool { return !validID.MatchString(s) }) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.ChangeNetwork(ctx, in)
	respond(w, v, err)
}

func (a *Agent) attachment(w http.ResponseWriter, r *http.Request) {
	id, service, way := r.PathValue("id"), r.PathValue("service"), r.PathValue("way")
	if !validID.MatchString(id) || !validID.MatchString(service) || (way != "in" && way != "out") {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.Attachment(r.Context(), id, service, way == "in")
	respond(w, v, err)
}

func (a *Agent) dropNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.DeleteNetwork(r.Context(), id))
}

func (a *Agent) swarm(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Swarm(r.Context())
	respond(w, v, err)
}

func (a *Agent) turnCluster(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.TurnCluster(r.Context(), core.ClusterAction(r.PathValue("action")))
	respond(w, v, err)
}

func (a *Agent) setNode(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.NodeOrder](w, r, smallOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.SetNode(ctx, r.PathValue("id"), in))
	}
}

func (a *Agent) dropNode(w http.ResponseWriter, r *http.Request) {
	respond(w, struct{}{}, a.reader.DropNode(r.Context(), r.PathValue("id")))
}

func (a *Agent) waste(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Waste(r.Context())
	respond(w, v, err)
}

func (a *Agent) engine(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), core.EngineWait)
	defer cancel()
	v, err := a.reader.Engine(ctx, r.URL.Query().Get("fresh") == "1")
	respond(w, v, err)
}

func (a *Agent) upgradeEngine(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.EngineOrder](w, r, smallOrder, core.EngineWait)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.UpgradeEngine(ctx, in))
	}
}

func (a *Agent) clean(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.CleanOrder](w, r, bigOrder)
	defer cancel()
	if ok {
		v, err := a.reader.Clean(ctx, in)
		respond(w, v, err)
	}
}

func (a *Agent) firewall(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Firewall(r.Context())
	respond(w, v, err)
}

func (a *Agent) sensor(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Sensor(r.Context())
	respond(w, v, err)
}

func (a *Agent) turnSensor(w http.ResponseWriter, r *http.Request) {
	way := r.PathValue("way")
	if way != "on" && way != "off" {
		respond(w, nil, core.ErrNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	respond(w, struct{}{}, a.reader.TurnSensor(ctx, way == "on"))
}

func (a *Agent) traffic(w http.ResponseWriter, r *http.Request) {
	started := false
	send := lineSender(w)
	err := a.reader.Traffic(r.Context(), func(t core.Traffic) error {
		started = true
		return send(t)
	})
	if !started {
		respond(w, struct{}{}, err)
	}
}

func (a *Agent) internet(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.InternetOrder](w, r, smallOrder)
	if ok {
		defer cancel()
		respond(w, struct{}{}, a.reader.SetInternet(ctx, in))
	}
}

func (a *Agent) callers(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.CallersOrder](w, r, smallOrder)
	if ok {
		defer cancel()
		respond(w, struct{}{}, a.reader.SetCallers(ctx, in))
	}
}

func (a *Agent) turnFirewall(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.FirewallOrder](w, r, smallOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.TurnFirewall(ctx, core.FirewallAction(r.PathValue("action")), in))
	}
}

func (a *Agent) openLocal(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.LocalOrder](w, r, smallOrder)
	defer cancel()
	switch {
	case !ok:
	case !validID.MatchString(in.Service):
		respond(w, nil, core.ErrNotFound)
	case in.Target < 1 || in.Target > 65535 || in.Port < 1024 || in.Port > 65535:
		respond(w, nil, core.Refusal("Choisissez un port entre 1024 et 65535."))
	default:
		respond(w, struct{}{}, a.reader.OpenLocal(ctx, in))
	}
}

func (a *Agent) openRelay(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.RelayOrder](w, r, smallOrder)
	defer cancel()
	switch {
	case !ok:
	case !validID.MatchString(in.Service) || in.Target < 1 || in.Target > 65535:
		respond(w, nil, core.ErrNotFound)
	default:
		v, err := a.reader.OpenRelay(ctx, in)
		respond(w, v, err)
	}
}

func (a *Agent) addDoor(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.DoorOrder](w, r, smallOrder)
	defer cancel()
	switch {
	case !ok:
	case in.Port < 1 || in.Port > 65535:
		respond(w, nil, core.Refusal("Le port est un nombre entre 1 et 65535."))
	default:
		v, err := a.reader.AddDoor(ctx, in)
		respond(w, v, err)
	}
}

func (a *Agent) addPassage(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.PassageSpec](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	err := in.Order.Check()
	if err == nil {
		err = a.reader.AddPassage(ctx, in)
	}
	respond(w, struct{}{}, err)
}

func (a *Agent) dropPassage(w http.ResponseWriter, r *http.Request) {
	respond(w, struct{}{}, a.reader.DropPassage(context.WithoutCancel(r.Context()), r.PathValue("space")+"/"+r.PathValue("name")))
}

func (a *Agent) closeLocal(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.CloseLocal(context.WithoutCancel(r.Context()), port))
}

func (a *Agent) run(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.ServiceOrder](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.RunService(ctx, id, in))
}

func (a *Agent) draft(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.Draft(r.Context(), id)
	respond(w, v, err)
}

func (a *Agent) update(w http.ResponseWriter, r *http.Request) {
	// Un service Compose attend le téléchargement de son image.
	in, ctx, cancel, ok := patient[core.DraftOrder](w, r, bigOrder, core.CertificateWait-100*time.Second)
	defer cancel()
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.UpdateService(ctx, id, in))
}

func (a *Agent) preview(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.Draft](w, r, bigOrder)
	defer cancel()
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.PreviewFile(ctx, id, in)
	respond(w, v, err)
}

func (a *Agent) create(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.DraftOrder](w, r, bigOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.CreateService(ctx, in)
	respond(w, v, err)
}

func (a *Agent) newSecret(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.SealedOrder](w, r, bigOrder)
	defer cancel()
	if !ok {
		return
	}
	if len(in.Value) == 0 || len(in.Value) > maxSecret {
		respond(w, nil, core.Refusal("La valeur d'un secret doit faire entre 1 octet et 500 Kio."))
		return
	}
	v, err := a.reader.CreateSecret(ctx, in)
	respond(w, v, err)
}

func (a *Agent) versions(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.ImageQuery](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.ImageVersions(ctx, in)
	respond(w, v, err)
}

func (a *Agent) shelf(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.ShelfQuery](w, r, bigOrder, core.ShelfWait+10*time.Second)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.AskShelf(ctx, in)
	respond(w, v, err)
}

func (a *Agent) scan(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.ScanOrder](w, r, smallOrder, core.ScanWait)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.Scan(ctx, in)
	respond(w, v, err)
}

func (a *Agent) sweep(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.SweepOrder](w, r, smallOrder, core.SweepWait)
	defer cancel()
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.SweepRegistry(ctx, id, in)
	respond(w, v, err)
}

func (a *Agent) kubePorts(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.KubePorts](w, r, smallOrder, core.KubeWait)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.SetKubePorts(ctx, in))
	}
}

func (a *Agent) kubeSite(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.KubeSite(r.Context())
	respond(w, v, err)
}

func (a *Agent) linkKube(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.KubeAccess](w, r, bigOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.LinkKube(ctx, in))
	}
}

func (a *Agent) unlinkKube(w http.ResponseWriter, r *http.Request) {
	respond(w, struct{}{}, a.reader.UnlinkKube(r.Context()))
}

func (a *Agent) turnKube(w http.ResponseWriter, r *http.Request) {
	_, ctx, cancel, ok := patient[struct{}](w, r, smallOrder, core.KubeWait)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.TurnKube(ctx, core.KubeAction(r.PathValue("action")))
	respond(w, v, err)
}

func (a *Agent) endScans(w http.ResponseWriter, r *http.Request) {
	respond(w, struct{}{}, a.reader.EndScans(r.Context()))
}

func (a *Agent) restore(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.RestoreOrder](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.Restore(ctx, id, in))
}

func (a *Agent) recreate(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[*core.RegistryAuth](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.Recreate(ctx, r.PathValue("name"), in)
	respond(w, v, err)
}

func (a *Agent) newVolume(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.VolumeOrder](w, r, smallOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.CreateVolume(ctx, in))
	}
}

func (a *Agent) saveTask(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.TaskOrder](w, r, smallOrder)
	defer cancel()
	if ok {
		v, err := a.reader.SaveTask(ctx, r.PathValue("id"), in)
		respond(w, v, err)
	}
}

func (a *Agent) turnTask(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	respond(w, struct{}{}, a.reader.TurnTask(ctx, r.PathValue("id"), core.TaskTurn(r.PathValue("turn"))))
}

func (a *Agent) dropVolume(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	respond(w, struct{}{}, a.reader.DropVolume(ctx, r.PathValue("name")))
}

func (a *Agent) post(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.Post](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.Post(ctx, in)
	respond(w, v, err)
}

func (a *Agent) pulse(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.Beat](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.Beat(ctx, in)
	respond(w, v, err)
}

func (a *Agent) git(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[[]core.GitQuery](w, r, bigOrder, 90*time.Second)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.AskGit(ctx, in)
	respond(w, v, err)
}

func (a *Agent) forget(w http.ResponseWriter, r *http.Request) {
	respond(w, struct{}{}, a.reader.Forget(r.Context(), r.PathValue("name")))
}

func (a *Agent) plan(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.ImportOrder](w, r, bigOrder, core.ImportWait)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.PlanImport(ctx, in)
	respond(w, v, err)
}

func (a *Agent) deploy(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.ImportOrder](w, r, bigOrder, core.ImportWait)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.Import(ctx, in)
	respond(w, v, err)
}

func (a *Agent) stackFile(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.StackFile(r.Context(), r.PathValue("name"))
	respond(w, v, err)
}

func (a *Agent) definition(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.Definition(r.Context(), r.PathValue("id"))
	respond(w, v, err)
}

func (a *Agent) redefine(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.DefinitionOrder](w, r, bigOrder)
	defer cancel()
	if ok {
		v, err := a.reader.Redefine(ctx, r.PathValue("id"), in)
		respond(w, v, err)
	}
}

func (a *Agent) npmLogin(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.NPMLogin](w, r, smallOrder)
	defer cancel()
	if ok {
		v, err := a.reader.LoginNPM(ctx, r.PathValue("id"), in)
		respond(w, v, err)
	}
}

func (a *Agent) domains(w http.ResponseWriter, r *http.Request) {
	token, ctx, cancel, ok := order[string](w, r, smallOrder)
	defer cancel()
	if ok {
		v, err := a.reader.Domains(ctx, r.PathValue("id"), token)
		respond(w, v, err)
	}
}

func (a *Agent) saveDomain(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.DomainOrder](w, r, smallOrder, core.CertificateWait)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.SaveDomain(ctx, r.PathValue("id"), in))
	}
}

func (a *Agent) splitDomain(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.SplitOrder](w, r, smallOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.SplitDomain(ctx, r.PathValue("id"), in))
	}
}

func (a *Agent) startTrial(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.TrialOrder](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.StartTrial(ctx, r.PathValue("id"), in)
	respond(w, v, err)
}

func (a *Agent) noteTrial(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.Trial](w, r, smallOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.NoteTrial(ctx, r.PathValue("id"), in))
	}
}

func (a *Agent) dropDomain(w http.ResponseWriter, r *http.Request) {
	a.oneDomain(w, r, a.reader.DropDomain)
}

func (a *Agent) switchDomain(w http.ResponseWriter, r *http.Request) {
	on := strings.Contains(r.URL.Path, "/enable/")
	a.oneDomain(w, r, func(ctx context.Context, service, token string, id int) error {
		return a.reader.SwitchDomain(ctx, service, token, id, on)
	})
}

func (a *Agent) oneDomain(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, service, token string, id int) error) {
	token, ctx, cancel, ok := order[string](w, r, smallOrder)
	defer cancel()
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("domain"))
	if err != nil {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, run(ctx, r.PathValue("id"), token, id))
}

func (a *Agent) vault(w http.ResponseWriter, r *http.Request) {
	password, ctx, cancel, ok := order[string](w, r, smallOrder)
	defer cancel()
	if ok {
		v, err := a.reader.Vault(ctx, password)
		respond(w, v, err)
	}
}

func (a *Agent) backup(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.VaultOrder](w, r, bigOrder)
	defer cancel()
	if ok {
		v, err := a.reader.Backup(ctx, in)
		respond(w, v, err)
	}
}

func (a *Agent) restoreVolume(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.RestoreVolume](w, r, smallOrder)
	defer cancel()
	if ok {
		v, err := a.reader.RestoreVolume(ctx, in)
		respond(w, v, err)
	}
}

func (a *Agent) vaultStatus(w http.ResponseWriter, r *http.Request) {
	v, err := a.reader.VaultStatus(r.Context())
	respond(w, v, err)
}

// lineSender écrit une valeur JSON par ligne et l'envoie aussitôt.
func (a *Agent) planMove(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.MoveOrder](w, r, bigOrder, core.MovePlanWait)
	defer cancel()
	if !ok {
		return
	}
	if slices.ContainsFunc(in.Services, func(s string) bool { return !validID.MatchString(s) }) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	v, err := a.reader.PlanMove(ctx, in)
	respond(w, v, err)
}

func (a *Agent) startMove(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.MoveOrder](w, r, bigOrder, core.MovePlanWait)
	defer cancel()
	if !ok {
		return
	}
	if slices.ContainsFunc(in.Services, func(s string) bool { return !validID.MatchString(s) }) {
		respond(w, nil, core.ErrNotFound)
		return
	}
	respond(w, struct{}{}, a.reader.StartMove(ctx, in))
}

func (a *Agent) stepMove(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.MoveStep](w, r, bigOrder)
	defer cancel()
	if ok {
		respond(w, struct{}{}, a.reader.StepMove(ctx, in))
	}
}

func lineSender(w http.ResponseWriter) func(any) error {
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc, ctl := json.NewEncoder(w), http.NewResponseController(w)
	return func(v any) error {
		if err := enc.Encode(v); err != nil {
			return err
		}
		return ctl.Flush()
	}
}

func respond(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	status := http.StatusOK
	var refusal core.Refusal
	switch {
	case errors.As(err, &refusal):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, core.ErrLogin):
		status = http.StatusUnauthorized
	case errors.Is(err, core.ErrNotManager):
		status = http.StatusConflict
	case errors.Is(err, core.ErrNotFound):
		status = http.StatusNotFound
	case err != nil:
		slog.Error("opération refusée par l'orchestrateur", "erreur", err)
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
	if err != nil {
		v = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (a *Agent) desk(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := order[core.DeskAsk](w, r, bigOrder)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.AskDesk(ctx, in)
	respond(w, v, err)
}

func (a *Agent) charts(w http.ResponseWriter, r *http.Request) {
	in, ctx, cancel, ok := patient[core.ChartQuery](w, r, smallOrder, core.ChartWait+10*time.Second)
	defer cancel()
	if !ok {
		return
	}
	v, err := a.reader.AskCharts(ctx, in)
	respond(w, v, err)
}
