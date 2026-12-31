// Package backup décide quand sauvegarder les volumes et conduit les
// restaurations. Le travail sur les données est fait par l'agent du serveur.
package backup

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // l'image ne contient pas les fuseaux horaires

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyPlan    = "backup.plan"
	keyLast    = "backup.last"
	keyChecked = "backup.checked"
	keySecret  = "backup.key"
	keyHalted  = "backup.halted"
	keyNight   = "backup.night" // début de la dernière nuit

	defaultKeep = 7
	poll        = time.Second
	// Un agent muet plus longtemps a perdu sa tâche.
	patience    = 3 * time.Minute
	verifyEvery = 7 * 24 * time.Hour
	fresh       = 10 * time.Minute
)

// Target désigne un volume sur un serveur.
type Target struct {
	Node string `json:"node" pattern:"^[a-z0-9]{10,64}$"`
	Name string `json:"name" maxLength:"255"`
}

// Plan règle la sauvegarde de nuit.
type Plan struct {
	Nightly bool `json:"nightly"`
	Hour    int  `json:"hour" minimum:"0" maximum:"23"`
	// Every est l'écart en heures. Une semaine tombe le dimanche.
	Every int    `json:"every" enum:"0,6,12,24,168"`
	Zone  string `json:"zone" maxLength:"64"`
	Keep  int    `json:"keep" minimum:"1" maximum:"365"`
	// Skip liste les volumes que la nuit laisse de côté.
	Skip []Target `json:"skip" maxItems:"500"`
}

type Fault struct {
	Target
	Reason string `json:"reason"`
}

// Run est le bilan d'une sauvegarde.
type Run struct {
	At     time.Time `json:"at"`
	End    time.Time `json:"end"`
	Auto   bool      `json:"auto"`
	Done   []Target  `json:"done"`
	Failed []Fault   `json:"failed"`
	Notes  []Fault   `json:"notes"`
}

// Work est ce qui se passe en ce moment.
type Work struct {
	Kind    string `json:"kind" enum:"backup,restore,drop"`
	Volume  Target `json:"volume"`
	Step    string `json:"step"`
	Percent int    `json:"percent"`
}

// Outcome est le résultat de la dernière restauration ou suppression.
type Outcome struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind" enum:"restore,drop"`
	Volume  Target    `json:"volume"`
	Problem string    `json:"problem"`
}

// Shelf est le dossier de sauvegarde d'un serveur.
type Shelf struct {
	Node string `json:"node"`
	core.Vault
	Problem string `json:"problem"`
}

// Report est tout ce que l'écran affiche. Next est vide sans sauvegarde de nuit.
type Report struct {
	Plan    Plan       `json:"plan"`
	HasKey  bool       `json:"hasKey"`
	Next    *time.Time `json:"next,omitempty"`
	Work    *Work      `json:"work,omitempty"`
	Last    *Run       `json:"last,omitempty"`
	Outcome *Outcome   `json:"outcome,omitempty"`
	Shelves []Shelf    `json:"shelves"`
}

type Infra interface {
	View() state.View
	Vault(node string) (core.VaultKeeper, error)
	RunService(ctx context.Context, id string, o core.ServiceOrder) error
	CopyCluster(ctx context.Context) error
}

type shelfCache struct {
	shelf Shelf
	at    time.Time
}

type Keeper struct {
	Store *store.Store
	Seal  *auth.Sealer
	Infra Infra
	// Record inscrit une ligne au journal.
	Record func(ctx context.Context, action, detail string)
	// Alert prévient d'un échec, ou d'une nuit réussie si good est vrai.
	Alert func(ctx context.Context, title, text string, good bool)

	mu      sync.Mutex
	life    context.Context
	work    *Work
	outcome *Outcome
	shelves map[string]shelfCache
	reading sync.Mutex // une seule lecture des dossiers à la fois
}

var errBusy = core.Refusal("Une sauvegarde ou une restauration est déjà en cours.")

func (k *Keeper) get(ctx context.Context, name string, into any) (bool, error) {
	raw, err := k.Store.GetSetting(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, into)
}

func (k *Keeper) put(ctx context.Context, name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: name, Value: raw})
}

type saved struct {
	Plan
	// Since est le moment où la nuit a été activée : elle n'a rien raté avant.
	Since time.Time
}

func (k *Keeper) plan(ctx context.Context) (saved, error) {
	p := saved{Plan: Plan{Hour: 3, Zone: "UTC", Keep: defaultKeep, Skip: []Target{}}}
	_, err := k.get(ctx, keyPlan, &p)
	return p, err
}

// SetPlan enregistre les réglages. La clé est créée avec la première activation.
func (k *Keeper) SetPlan(ctx context.Context, p Plan) error {
	if _, err := time.LoadLocation(p.Zone); err != nil || p.Zone == "" || p.Zone == "Local" {
		return core.Refusal("Ce fuseau horaire est inconnu.")
	}
	old, err := k.plan(ctx)
	if err != nil {
		return err
	}
	next := saved{Plan: p, Since: old.Since}
	if p.Nightly && (!old.Nightly || old.Hour != p.Hour || old.Every != p.Every || old.Zone != p.Zone) {
		next.Since = time.Now()
	}
	if p.Nightly {
		if _, err := k.Key(ctx, true); err != nil {
			return err
		}
	}
	return k.put(ctx, keyPlan, next)
}

// last est la dernière heure prévue avant maintenant, next la suivante.
func (p Plan) around(now time.Time) (last, next time.Time) {
	zone, err := time.LoadLocation(p.Zone)
	if err != nil {
		zone = time.UTC
	}
	t := now.In(zone)
	at := func(day int) time.Time { return time.Date(t.Year(), t.Month(), t.Day()+day, p.Hour, 0, 0, 0, zone) }
	switch p.Every {
	case 6, 12:
		// Toujours à l'heure de l'horloge, même le jour d'un changement d'heure.
		slot := func(n int) time.Time {
			return time.Date(t.Year(), t.Month(), t.Day(), p.Hour+n*p.Every, 0, 0, 0, zone)
		}
		for n := -24 / p.Every; ; n++ {
			if s := slot(n + 1); s.After(now) {
				return slot(n), s
			}
		}
	case 168:
		day := -int(t.Weekday())
		if at(day).After(now) {
			day -= 7
		}
		return at(day), at(day + 7)
	}
	if today := at(0); !today.After(now) {
		return today, at(1)
	}
	return at(-1), at(0)
}

// Key lit la clé qui chiffre les copies, et la crée au besoin.
func (k *Keeper) Key(ctx context.Context, create bool) (string, error) {
	raw, err := k.Store.GetSetting(ctx, keySecret)
	if err == nil {
		plain, err := k.Seal.Open(raw, keySecret)
		return string(plain), err
	}
	if !errors.Is(err, sql.ErrNoRows) || !create {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	b := make([]byte, 25)
	_, _ = rand.Read(b)
	text := base32.StdEncoding.EncodeToString(b) // 40 caractères
	var parts []string
	for part := range slices.Chunk([]byte(text), 5) {
		parts = append(parts, string(part))
	}
	key := strings.Join(parts, "-")
	return key, k.saveKey(ctx, key)
}

func (k *Keeper) saveKey(ctx context.Context, key string) error {
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keySecret, Value: k.Seal.Seal([]byte(key), keySecret)})
}

// AdoptKey reprend la clé d'une installation précédente, si elle ouvre bien
// les copies présentes.
func (k *Keeper) AdoptKey(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	opened := false
	for _, s := range k.read(ctx, key) {
		if s.Problem != "" {
			return core.Refusal("Cette clé n'ouvre pas les sauvegardes présentes.")
		}
		opened = opened || len(s.Snapshots) > 0
	}
	if !opened {
		return core.Refusal("Aucune sauvegarde à ouvrir avec cette clé.")
	}
	if err := k.saveKey(ctx, key); err != nil {
		return err
	}
	k.forget()
	return nil
}

func (k *Keeper) forget() { k.mu.Lock(); k.shelves = nil; k.mu.Unlock() }

// read ouvre le dossier de chaque serveur.
func (k *Keeper) read(ctx context.Context, key string) []Shelf {
	nodes := k.Infra.View().Agents
	out := make([]Shelf, len(nodes))
	var wg sync.WaitGroup
	for i, node := range nodes {
		wg.Go(func() {
			out[i] = Shelf{Node: node, Vault: core.Vault{Snapshots: []core.Snapshot{}}}
			agent, err := k.Infra.Vault(node)
			var v core.Vault
			if err == nil {
				v, err = agent.Vault(ctx, key)
			}
			if err != nil {
				slog.Error("lire les sauvegardes", "serveur", node, "erreur", err)
				out[i].Problem = err.Error()
				return
			}
			v.Snapshots = append([]core.Snapshot{}, v.Snapshots...)
			out[i].Vault = v
		})
	}
	wg.Wait()
	return out
}

// Report rassemble l'état des sauvegardes. Lire les dossiers demande quelques
// secondes : le résultat est gardé jusqu'au prochain changement.
func (k *Keeper) Report(ctx context.Context) (Report, error) {
	p, err := k.plan(ctx)
	if err != nil {
		return Report{}, err
	}
	out := Report{Plan: p.Plan, Shelves: []Shelf{}}
	if p.Skip == nil {
		out.Plan.Skip = []Target{}
	}
	if p.Nightly {
		_, next := p.around(time.Now())
		out.Next = &next
	}
	var last Run
	if ok, err := k.get(ctx, keyLast, &last); err != nil {
		return out, err
	} else if ok {
		out.Last = &last
	}
	key, err := k.Key(ctx, false)
	if err != nil {
		return out, err
	}
	out.HasKey = key != ""
	k.mu.Lock()
	if k.work != nil {
		w := *k.work
		out.Work = &w
	}
	out.Outcome = k.outcome
	k.mu.Unlock()

	k.reading.Lock()
	defer k.reading.Unlock()
	nodes := k.Infra.View().Agents
	k.mu.Lock()
	stale := slices.ContainsFunc(nodes, func(n string) bool {
		c, ok := k.shelves[n]
		return !ok || time.Since(c.at) > fresh || (c.shelf.Problem != "" && time.Since(c.at) > time.Minute)
	})
	k.mu.Unlock()
	// Sans clé, une lecture dit si un dossier d'une ancienne installation attend la sienne.
	if stale && len(nodes) > 0 {
		list := k.read(ctx, or(key, "aucune"))
		k.mu.Lock()
		k.shelves = map[string]shelfCache{}
		for _, s := range list {
			k.shelves[s.Node] = shelfCache{s, time.Now()}
		}
		k.mu.Unlock()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, n := range nodes {
		if c, ok := k.shelves[n]; ok {
			out.Shelves = append(out.Shelves, c.shelf)
		}
	}
	return out, nil
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

var anonymous = regexp.MustCompile(`^[0-9a-f]{64}$`)

// chosen liste les volumes que la nuit copie.
func (p Plan) chosen(v state.View) []Target {
	out := []Target{}
	for _, x := range v.Volumes {
		it := Target{x.NodeID, x.Name}
		if x.Driver == "local" && !x.Kube && !anonymous.MatchString(x.Name) && !core.Reserved(x.Name) && !core.Reserved(x.Stack) && !slices.Contains(p.Skip, it) {
			out = append(out, it)
		}
	}
	return out
}

// begin réserve la place pour une seule tâche à la fois.
func (k *Keeper) begin(kind string, v Target, run func(context.Context)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.work != nil {
		return errBusy
	}
	if k.life == nil {
		return core.Refusal("Nexora démarre. Réessayez dans un instant.")
	}
	k.work = &Work{Kind: kind, Volume: v, Step: "Préparation"}
	ctx := k.life
	go func() {
		run(ctx)
		k.mu.Lock()
		k.work, k.shelves = nil, nil
		k.mu.Unlock()
	}()
	return nil
}

func (k *Keeper) show(node string, s core.VaultStatus) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.work == nil {
		return
	}
	if s.Volume != "" {
		k.work.Volume = Target{node, s.Volume}
	}
	k.work.Step, k.work.Percent = s.Step, s.Percent
}

// follow attend la fin d'une tâche de l'agent.
func (k *Keeper) follow(ctx context.Context, node string, job int64) (core.VaultStatus, error) {
	heard := time.Now()
	for {
		select {
		case <-ctx.Done():
			return core.VaultStatus{}, ctx.Err()
		case <-time.After(poll):
		}
		var s core.VaultStatus
		agent, err := k.Infra.Vault(node)
		if err == nil {
			s, err = agent.VaultStatus(ctx)
		}
		if err != nil {
			if time.Since(heard) > patience {
				return s, errors.New("L'agent de ce serveur ne répond plus.")
			}
			continue
		}
		heard = time.Now()
		if s.Job != job {
			return core.VaultStatus{}, errors.New("L'agent de ce serveur a redémarré avant la fin.")
		}
		if !s.Busy {
			return s, nil
		}
		k.show(node, s)
	}
}

// Backup copie des volumes, ou ceux de la nuit si la liste est vide.
func (k *Keeper) Backup(ctx context.Context, volumes []Target, auto bool) error {
	p, err := k.plan(ctx)
	if err != nil {
		return err
	}
	view := k.Infra.View()
	if len(volumes) == 0 {
		volumes = p.chosen(view)
	}
	for _, v := range volumes {
		if !slices.ContainsFunc(view.Volumes, func(x core.Volume) bool { return x.NodeID == v.Node && x.Name == v.Name }) {
			return core.Refusal("Le volume " + v.Name + " n'existe plus.")
		}
	}
	if len(volumes) == 0 {
		return core.Refusal("Aucun volume à sauvegarder.")
	}
	key, err := k.Key(ctx, true)
	if err != nil {
		return err
	}
	return k.begin("backup", Target{}, func(ctx context.Context) {
		run := k.backup(ctx, key, volumes, p.Keep)
		run.Auto = auto
		if auto {
			if err := k.Infra.CopyCluster(ctx); err != nil {
				run.Failed = append(run.Failed, Fault{Target{"", "État de Swarm"}, err.Error()})
			}
		}
		// Un serveur qui s'arrête ne perd pas le bilan.
		ctx = context.WithoutCancel(ctx)
		if err := k.put(ctx, keyLast, run); err != nil {
			slog.Error("garder le bilan de la sauvegarde", "erreur", err)
		}
		k.Record(ctx, "Volumes sauvegardés", summary(run))
		k.announce(ctx, run)
	})
}

func (k *Keeper) announce(ctx context.Context, r Run) {
	if len(r.Failed) == 0 {
		if r.Auto {
			k.Alert(ctx, "Sauvegarde de nuit réussie", fmt.Sprintf("Volumes copiés : %d.", len(r.Done)), true)
		}
		return
	}
	lines := []string{fmt.Sprintf("Volumes copiés : %d sur %d.", len(r.Done), len(r.Done)+len(r.Failed))}
	for _, f := range r.Failed {
		lines = append(lines, or(f.Name, "Rangement")+" : "+f.Reason)
	}
	k.Alert(ctx, "Sauvegarde en échec", strings.Join(lines, "\n"), false)
}

func summary(r Run) string {
	text := fmt.Sprintf("%d sur %d", len(r.Done), len(r.Done)+len(r.Failed))
	if r.Auto {
		text += ", chaque nuit"
	}
	if len(r.Failed) > 0 {
		text += ", en échec : "
		for i, f := range r.Failed {
			if i > 0 {
				text += ", "
			}
			text += or(f.Name, "rangement")
		}
	}
	return text
}

func (k *Keeper) backup(ctx context.Context, key string, volumes []Target, keep int) Run {
	run := Run{At: time.Now(), Done: []Target{}, Failed: []Fault{}, Notes: []Fault{}}
	by, order := map[string][]string{}, []string{}
	for _, v := range volumes {
		if by[v.Node] == nil {
			order = append(order, v.Node)
		}
		by[v.Node] = append(by[v.Node], v.Name)
	}
	var checked time.Time
	_, _ = k.get(ctx, keyChecked, &checked)
	verify := time.Since(checked) > verifyEvery
	for _, node := range order {
		names := by[node]
		var s core.VaultStatus
		agent, err := k.Infra.Vault(node)
		if err == nil {
			var job int64
			if job, err = agent.Backup(ctx, core.VaultOrder{Password: key, Volumes: names, Keep: keep, Verify: verify}); err == nil {
				s, err = k.follow(ctx, node, job)
			}
		}
		if err != nil {
			slog.Error("sauvegarder les volumes", "serveur", node, "erreur", err)
			for _, n := range names {
				run.Failed = append(run.Failed, Fault{Target{node, n}, err.Error()})
			}
			continue
		}
		for _, n := range s.Done {
			run.Done = append(run.Done, Target{node, n})
		}
		for _, f := range s.Failed {
			run.Failed = append(run.Failed, Fault{Target{node, f.Volume}, f.Reason})
		}
		for _, f := range s.Notes {
			run.Notes = append(run.Notes, Fault{Target{node, f.Volume}, f.Reason})
		}
	}
	run.End = time.Now()
	if verify && len(run.Failed) == 0 {
		_ = k.put(ctx, keyChecked, run.End)
	}
	return run
}

func (k *Keeper) settle(ctx context.Context, kind string, v Target, err error) {
	o := &Outcome{At: time.Now(), Kind: kind, Volume: v}
	if err != nil {
		o.Problem = err.Error()
	}
	k.mu.Lock()
	k.outcome = o
	k.mu.Unlock()
	action := map[string]string{"restore": "Volume restauré", "drop": "Sauvegardes supprimées"}[kind]
	detail := v.Name
	if err != nil {
		if kind == "restore" {
			k.Alert(context.WithoutCancel(ctx), "Restauration en échec", or(v.Name, "Volume")+" : "+err.Error(), false)
		}
		detail += ", en échec : " + err.Error()
	}
	k.Record(context.WithoutCancel(ctx), action, detail)
}

// Drop supprime des copies d'un volume.
func (k *Keeper) Drop(ctx context.Context, v Target, ids []string) error {
	key, err := k.Key(ctx, false)
	if err != nil {
		return err
	}
	return k.begin("drop", v, func(ctx context.Context) {
		k.settle(ctx, "drop", v, k.job(ctx, v, func(a core.VaultKeeper) (int64, error) {
			return a.Backup(ctx, core.VaultOrder{Password: key, Volumes: []string{}, Drop: ids})
		}))
	})
}

type brokenError struct{ error }

func (k *Keeper) job(ctx context.Context, v Target, start func(core.VaultKeeper) (int64, error)) error {
	agent, err := k.Infra.Vault(v.Node)
	if err != nil {
		return err
	}
	job, err := start(agent)
	if err != nil {
		return err
	}
	s, err := k.follow(ctx, v.Node, job)
	if err != nil {
		return brokenError{err} // l'état du volume est inconnu
	}
	if len(s.Failed) == 0 {
		return nil
	}
	err = errors.New(s.Failed[0].Reason)
	if s.Broken {
		return brokenError{err}
	}
	return err
}

// users liste les services à arrêter pendant la restauration d'un volume.
func users(view state.View, v Target) []core.Service {
	out := []core.Service{}
	for _, s := range view.Services {
		uses := slices.ContainsFunc(s.Mounts, func(m core.Mount) bool { return m.Type == "volume" && m.Source == v.Name })
		here := func(t core.ServiceTask) bool { return t.NodeID == v.Node }
		if uses && s.Desired > 0 && (s.Orchestrator != core.KindCompose || slices.ContainsFunc(s.Tasks, here)) {
			out = append(out, s)
		}
	}
	return out
}

// Restore arrête les services d'un volume, le remet dans l'état d'une copie,
// puis les redémarre.
func (k *Keeper) Restore(ctx context.Context, v Target, snapshot string) error {
	if core.Reserved(v.Name) {
		return core.Refusal("Ce volume ne peut pas être restauré ici.")
	}
	key, err := k.Key(ctx, false)
	if err != nil {
		return err
	}
	stop := users(k.Infra.View(), v)
	for _, s := range stop {
		if s.Mode == "global" {
			return core.Refusal(s.Name + " tourne sur tous les serveurs et ne peut pas être arrêté d'ici. Retirez-lui ce volume, puis recommencez.")
		}
	}
	return k.begin("restore", v, func(ctx context.Context) {
		k.settle(ctx, "restore", v, k.restore(ctx, key, v, snapshot, stop))
	})
}

func (k *Keeper) restore(ctx context.Context, key string, v Target, snapshot string, stop []core.Service) error {
	k.show(v.Node, core.VaultStatus{Step: "Arrêt des services"})
	halted := []string{}
	for _, s := range stop {
		halted = append(halted, s.ID)
	}
	// Si Nexora s'arrête au milieu, il saura quels services redémarrer.
	if err := k.put(ctx, keyHalted, halted); err != nil {
		return err
	}
	var err error
	for _, s := range stop {
		if err = k.Infra.RunService(ctx, s.ID, core.ServiceOrder{Action: core.ActionStop}); err != nil {
			err = fmt.Errorf("%s n'a pas pu être arrêté, rien n'a été restauré : %w", s.Name, err)
			break
		}
	}
	if err == nil {
		err = k.job(ctx, v, func(a core.VaultKeeper) (int64, error) {
			return a.RestoreVolume(ctx, core.RestoreVolume{Password: key, Volume: v.Name, Snapshot: snapshot})
		})
	}
	if ctx.Err() != nil {
		return err // la suite se fait au prochain démarrage
	}
	var broken brokenError
	if errors.As(err, &broken) {
		_ = k.Store.DeleteSetting(ctx, keyHalted)
		if len(stop) > 0 {
			return fmt.Errorf("%w Les services restent arrêtés : %s.", err, names(stop))
		}
		return err
	}
	k.show(v.Node, core.VaultStatus{Step: "Redémarrage des services"})
	return errors.Join(err, k.wake(ctx, halted))
}

func names(list []core.Service) string {
	out := []string{}
	for _, s := range list {
		out = append(out, s.Name)
	}
	return strings.Join(out, ", ")
}

// wake redémarre les services arrêtés pour une restauration.
func (k *Keeper) wake(ctx context.Context, ids []string) error {
	var failed []string
	view := k.Infra.View()
	for _, id := range ids {
		var err error
		for range 5 {
			if err = k.Infra.RunService(ctx, id, core.ServiceOrder{Action: core.ActionStart}); err == nil || errors.Is(err, core.ErrNotFound) {
				break
			}
			time.Sleep(3 * time.Second)
		}
		if err != nil {
			slog.Error("redémarrer un service après restauration", "service", id, "erreur", err)
			name := id
			if i := slices.IndexFunc(view.Services, func(s core.Service) bool { return s.ID == id }); i >= 0 {
				name = view.Services[i].Name
			}
			failed = append(failed, name)
		}
	}
	if err := k.Store.DeleteSetting(ctx, keyHalted); err != nil {
		slog.Error("oublier les services arrêtés", "erreur", err)
	}
	if len(failed) > 0 {
		return fmt.Errorf("Ces services n'ont pas redémarré : %s. Démarrez-les depuis leur fiche.", strings.Join(failed, ", "))
	}
	return nil
}

// resume termine une restauration que l'arrêt de Nexora a interrompue.
func (k *Keeper) resume(ctx context.Context) {
	var ids []string
	if ok, err := k.get(ctx, keyHalted, &ids); err != nil || !ok {
		return
	}
	err := k.begin("restore", Target{}, func(ctx context.Context) {
		known, broken := false, false
		for _, node := range k.Infra.View().Agents {
			agent, err := k.Infra.Vault(node)
			if err != nil {
				continue
			}
			s, err := agent.VaultStatus(ctx)
			if err != nil || s.Job == 0 {
				continue
			}
			if s.Busy {
				if s, err = k.follow(ctx, node, s.Job); err != nil {
					continue
				}
			}
			known, broken = true, broken || s.Broken
		}
		if ctx.Err() != nil {
			return
		}
		if !known || broken {
			_ = k.Store.DeleteSetting(ctx, keyHalted)
			k.settle(ctx, "restore", Target{}, errors.New("La restauration a été interrompue et ses services restent arrêtés. Restaurez de nouveau le volume, puis démarrez-les."))
			return
		}
		k.settle(ctx, "restore", Target{}, k.wake(ctx, ids))
	})
	if err != nil {
		slog.Error("reprendre une restauration", "erreur", err)
	}
}

// Run lance les sauvegardes de nuit. Une nuit manquée est rattrapée.
func (k *Keeper) Run(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	resumed := false
	for {
		if v := k.Infra.View(); v.Online && len(v.Agents) > 0 {
			k.mu.Lock()
			k.life = ctx
			k.mu.Unlock()
			if !resumed {
				resumed = true
				k.resume(ctx)
			}
			if err := k.nightly(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("sauvegarde de nuit", "erreur", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-k.soon(resumed):
		}
	}
}

// soon rapproche les essais tant que l'agent n'a pas répondu.
func (k *Keeper) soon(ready bool) <-chan time.Time {
	if ready {
		return nil
	}
	return time.After(2 * time.Second)
}

func (k *Keeper) nightly(ctx context.Context, now time.Time) error {
	p, err := k.plan(ctx)
	if err != nil || !p.Nightly {
		return err
	}
	due, _ := p.around(now)
	var last time.Time
	if _, err := k.get(ctx, keyNight, &last); err != nil {
		return err
	}
	if due.Before(p.Since) || !last.Before(due) {
		return nil
	}
	if err := k.Backup(ctx, nil, true); err != nil {
		if errors.Is(err, errBusy) {
			return nil // au prochain passage
		}
		_ = k.put(ctx, keyNight, now)
		return err
	}
	return k.put(ctx, keyNight, now)
}
