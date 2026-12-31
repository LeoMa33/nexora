// Package duty fait à heure fixe l'entretien que Nexora sait déjà faire à la
// demande. Rien n'est actif au départ.
package duty

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/flaws"
	"github.com/LeoMa33/nexora/internal/registry"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyDuties = "duties"
	every     = 20 * time.Second
	late      = 2 * time.Hour // plus tard, attendre la fois suivante
	scanWait  = 3 * time.Hour
)

type Kind string

const (
	Sweep Kind = "sweep" // rendre la place d'un registre installé ici
	Scan  Kind = "scan"  // chercher les failles des images en service
	Disk  Kind = "disk"  // supprimer les images qui ne servent plus
)

// Chore est ce que l'utilisateur règle.
type Chore struct {
	On       bool   `json:"on"`
	Schedule string `json:"schedule" minLength:"9" maxLength:"100"`
	Zone     string `json:"zone" maxLength:"60"`
	// Service est le nom du registre à nettoyer.
	Service string `json:"service" maxLength:"128"`
	// Untagged retire aussi les versions que plus aucune étiquette ne désigne.
	Untagged bool `json:"untagged"`
}

// Passed est le résultat du dernier passage.
type Passed struct {
	At   time.Time `json:"at"`
	End  time.Time `json:"end"`
	Good bool      `json:"good"`
	Text string    `json:"text"`
}

type Duty struct {
	Kind    Kind       `json:"kind" enum:"disk,sweep,scan"`
	Plan    Chore      `json:"plan"`
	Next    *time.Time `json:"next,omitempty"`
	Running bool       `json:"running"`
	Last    *Passed    `json:"last,omitempty"`
}

// saved est gardé entre deux démarrages. Since est le moment à partir duquel
// chercher le passage suivant.
type saved struct {
	Plan  Chore     `json:"plan"`
	Since time.Time `json:"since"`
	Last  *Passed   `json:"last,omitempty"`
}

type Infra interface {
	View() state.View
	SweepRegistry(ctx context.Context, id string, o core.SweepOrder) (core.Sweep, error)
	Waste(ctx context.Context, node string) (core.Waste, error)
	Clean(ctx context.Context, node string, o core.CleanOrder) (core.Cleaned, error)
}

type Scans interface {
	List(ctx context.Context) ([]flaws.Status, error)
	Ask(images []string) error
}

type Keeper struct {
	Store *store.Store
	Infra Infra
	Scans Scans
	// Alert prévient l'utilisateur, Record écrit au journal.
	Alert  func(ctx context.Context, title, text string, good bool)
	Record func(ctx context.Context, action, detail string)

	mu      sync.Mutex
	running map[Kind]bool
	now     chan Kind
	once    sync.Once
}

func (k *Keeper) asked() chan Kind {
	k.once.Do(func() { k.now, k.running = make(chan Kind, 4), map[Kind]bool{} })
	return k.now
}

func (k *Keeper) load(ctx context.Context) (map[Kind]saved, error) {
	out := map[Kind]saved{
		Sweep: {Plan: Chore{Schedule: "0 4 1 * *", Zone: "Europe/Paris"}},
		Scan:  {Plan: Chore{Schedule: "0 5 * * *", Zone: "Europe/Paris"}},
		Disk:  {Plan: Chore{Schedule: "0 4 * * 0", Zone: "Europe/Paris"}},
	}
	raw, err := k.Store.GetSetting(ctx, keyDuties)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (k *Keeper) change(ctx context.Context, kind Kind, edit func(*saved)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	all, err := k.load(ctx)
	if err != nil {
		return err
	}
	s := all[kind]
	edit(&s)
	all[kind] = s
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyDuties, Value: raw})
}

func (k *Keeper) List(ctx context.Context) ([]Duty, error) {
	k.asked()
	all, err := k.load(ctx)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []Duty{}
	for _, kind := range []Kind{Disk, Sweep, Scan} {
		s := all[kind]
		d := Duty{Kind: kind, Plan: s.Plan, Last: s.Last, Running: k.running[kind]}
		if s.Plan.On {
			d.Next, _ = core.NextRun(s.Plan.Schedule, s.Plan.Zone, time.Now())
		}
		out = append(out, d)
	}
	return out, nil
}

func (k *Keeper) Set(ctx context.Context, kind Kind, p Chore) error {
	if _, err := core.NextRun(p.Schedule, p.Zone, time.Now()); err != nil {
		return err
	}
	if kind == Sweep && p.On {
		if _, err := k.shelf(p.Service); err != nil {
			return err
		}
	}
	return k.change(ctx, kind, func(s *saved) { s.Plan, s.Since = p, time.Now() })
}

// Run demande un passage tout de suite.
func (k *Keeper) Run(ctx context.Context, kind Kind) error {
	ch := k.asked()
	all, err := k.load(ctx)
	if err != nil {
		return err
	}
	if kind == Sweep {
		if _, err := k.shelf(all[kind].Plan.Service); err != nil {
			return err
		}
	}
	k.mu.Lock()
	busy := k.running[kind]
	k.mu.Unlock()
	if busy {
		return core.Refusal("Ce travail est déjà en cours.")
	}
	select {
	case ch <- kind:
		return nil
	default:
		return core.Refusal("Ce travail est déjà demandé.")
	}
}

func (k *Keeper) shelf(name string) (core.Service, error) {
	view := k.Infra.View()
	if name == "" {
		return core.Service{}, core.Refusal("Choisissez le registre à nettoyer.")
	}
	if !view.Online {
		return core.Service{}, core.Refusal("Nexora ne voit pas vos services en ce moment : il ne peut pas savoir quelles versions servent encore.")
	}
	i := slices.IndexFunc(view.Services, func(s core.Service) bool { return s.Name == name })
	if i < 0 {
		return core.Service{}, core.Refusal("Le registre " + name + " n'existe plus.")
	}
	return view.Services[i], nil
}

func (k *Keeper) Loop(ctx context.Context) {
	ch := k.asked()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case kind := <-ch:
			k.do(ctx, kind)
		case <-tick.C:
			k.due(ctx, time.Now())
		}
	}
}

func (k *Keeper) due(ctx context.Context, now time.Time) {
	all, err := k.load(ctx)
	if err != nil {
		slog.Error("lire l'entretien prévu", "erreur", err)
		return
	}
	for _, kind := range []Kind{Disk, Sweep, Scan} {
		s := all[kind]
		if !s.Plan.On || !k.Infra.View().Ready {
			continue
		}
		at, err := core.NextRun(s.Plan.Schedule, s.Plan.Zone, s.Since)
		if err != nil || at == nil || at.After(now) {
			continue
		}
		if now.Sub(*at) > late {
			_ = k.change(ctx, kind, func(s *saved) { s.Since = now })
			continue
		}
		k.do(ctx, kind)
	}
}

func (k *Keeper) do(ctx context.Context, kind Kind) {
	set := func(on bool) { k.mu.Lock(); k.running[kind] = on; k.mu.Unlock() }
	set(true)
	defer set(false)
	all, err := k.load(ctx)
	if err != nil {
		slog.Error("lire l'entretien prévu", "erreur", err)
		return
	}
	from := time.Now()
	var text string
	var warn bool
	title := map[Kind]string{Sweep: "Nettoyage du registre", Scan: "Recherche de failles", Disk: "Nettoyage du disque"}[kind]
	switch kind {
	case Sweep:
		text, err = k.sweep(ctx, all[kind].Plan)
	case Disk:
		text, err = k.disk(ctx)
	default:
		text, warn, err = k.scan(ctx)
	}
	if ctx.Err() != nil {
		return // Nexora s'arrête : le passage reprendra au démarrage
	}
	if err != nil {
		var said core.Refusal
		if text = "Le détail est dans les logs de Nexora."; errors.As(err, &said) {
			text = said.Error()
		} else {
			slog.Error("entretien", "travail", kind, "erreur", err)
		}
		k.Alert(ctx, title+" en échec", text, false)
	} else if warn {
		k.Alert(ctx, title+" : à regarder", text, false)
	}
	k.Record(ctx, title, text)
	if err := k.change(ctx, kind, func(s *saved) {
		s.Since, s.Last = time.Now(), &Passed{At: from, End: time.Now(), Good: err == nil, Text: text}
	}); err != nil {
		slog.Error("noter l'entretien", "erreur", err)
	}
}

func (k *Keeper) sweep(ctx context.Context, p Chore) (string, error) {
	s, err := k.shelf(p.Service)
	if err != nil {
		return "", err
	}
	o := core.SweepOrder{Untagged: p.Untagged, Names: true, Keep: registry.InUse(k.Infra.View().All())}
	// L'aperçu d'abord : sans rien à rendre, le registre n'a pas à s'arrêter.
	plan, err := k.Infra.SweepRegistry(ctx, s.ID, o)
	if err != nil {
		return "", err
	}
	if len(plan.Kept) > 0 {
		return "", core.Refusal(fmt.Sprintf("%s. Des services utilisent encore des versions sans étiquette : %s", s.Name, strings.Join(plan.Kept[:min(3, len(plan.Kept))], ", ")))
	}
	if plan.Blobs == 0 && len(plan.Images) == 0 && len(plan.Empty) == 0 {
		return s.Name + ", rien à libérer", nil
	}
	o.Apply = true
	done, err := k.Infra.SweepRegistry(ctx, s.ID, o)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s, %d Mo libérés", s.Name, done.Bytes/1_000_000), nil
}

// disk supprime les images inutilisées de chaque serveur.
func (k *Keeper) disk(ctx context.Context) (string, error) {
	view := k.Infra.View()
	if !view.Online {
		return "", core.Refusal("Nexora ne voit pas vos services en ce moment : il ne peut pas savoir quelles images servent encore.")
	}
	var freed int64
	gone, failed := 0, []string{}
	for _, n := range view.Nodes {
		if !n.Ready {
			failed = append(failed, n.Name+" ne répond pas")
			continue
		}
		waste, err := k.Infra.Waste(ctx, n.ID)
		if err != nil {
			return "", err
		}
		o := core.CleanOrder{Images: spare(waste.Images), Containers: []string{}, Cache: waste.Cache > 0}
		if len(o.Images) == 0 && !o.Cache {
			continue
		}
		done, err := k.Infra.Clean(ctx, n.ID, o)
		if err != nil {
			return "", err
		}
		freed, gone, failed = freed+done.Freed, gone+len(o.Images)-len(done.Failed), append(failed, done.Failed...)
	}
	if len(failed) > 0 {
		return "", core.Refusal(fmt.Sprintf("%d Mo libérés. Non supprimé : %s", freed/1_000_000, strings.Join(failed[:min(3, len(failed))], " ; ")))
	}
	return fmt.Sprintf("%s, %d Mo libérés", count(gone, "image supprimée", "images supprimées"), freed/1_000_000), nil
}

// spare choisit les images à supprimer sans personne pour regarder : jamais une
// image construite ici, qu'aucun registre ne rendrait, et pour chaque nom la
// plus récente reste, en plus de celle en service et de la précédente.
func spare(list []core.WasteImage) []string {
	sorted := slices.SortedFunc(slices.Values(list), func(a, b core.WasteImage) int { return b.Created.Compare(a.Created) })
	out, kept := []string{}, map[string]bool{}
	for _, i := range sorted {
		if i.Local {
			continue
		}
		keep := false
		for _, t := range i.Tags {
			name := t
			if at := strings.LastIndex(t, ":"); at > strings.LastIndex(t, "/") {
				name = t[:at]
			}
			if !kept[name] {
				kept[name], keep = true, true
			}
		}
		if !keep {
			out = append(out, i.ID)
		}
	}
	return out
}

// scan cherche les failles de chaque image, et compare à la fois d'avant.
func (k *Keeper) scan(ctx context.Context) (text string, warn bool, err error) {
	before, err := k.Scans.List(ctx)
	if err != nil || len(before) == 0 {
		return "aucune image en service", false, err
	}
	known, images := map[string]bool{}, []string{}
	for _, s := range before {
		images = append(images, s.Image)
		if s.Result != nil {
			for _, f := range s.Result.Flaws {
				known[s.Image+f.ID+f.Package] = true
			}
		}
	}
	if err := k.Scans.Ask(images); err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(ctx, scanWait)
	defer cancel()
	var after []flaws.Status
	for {
		select {
		case <-ctx.Done():
			return "", false, core.Refusal("La recherche n'a pas fini en trois heures.")
		case <-time.After(3 * time.Second):
		}
		if after, err = k.Scans.List(ctx); err != nil {
			return "", false, err
		}
		if !slices.ContainsFunc(after, func(s flaws.Status) bool { return s.State == "running" || s.State == "waiting" }) {
			break
		}
	}
	text, warn = verdict(before, after, known)
	return text, warn, nil
}

// verdict résume une recherche. Seules les failles nouvelles et graves qui ont
// déjà une correction méritent une alerte.
func verdict(before, after []flaws.Status, known map[string]bool) (string, bool) {
	fresh, services, failed, grave := 0, []string{}, 0, 0
	seen := func(image string) bool {
		return slices.ContainsFunc(before, func(s flaws.Status) bool { return s.Image == image && s.Result != nil })
	}
	for _, s := range after {
		if s.State == "failed" {
			failed++
		}
		if s.Result == nil {
			continue
		}
		grave += s.Result.Critical
		if !seen(s.Image) {
			continue // jamais vérifiée jusque-là : rien à comparer
		}
		n := 0
		for _, f := range s.Result.Flaws {
			if f.Severity == "critical" && f.Fixed != "" && !known[s.Image+f.ID+f.Package] {
				n++
			}
		}
		if n > 0 {
			fresh += n
			services = append(services, s.Services...)
		}
	}
	parts := []string{count(len(after), "image vérifiée", "images vérifiées")}
	if fresh > 0 {
		parts = append(parts, count(fresh, "nouvelle faille critique à corriger", "nouvelles failles critiques à corriger")+" dans "+strings.Join(slices.Compact(services), ", "))
	} else {
		parts = append(parts, cmp.Or(map[bool]string{true: "aucune faille critique"}[grave == 0], "aucune nouvelle faille critique à corriger"))
	}
	if failed > 0 {
		parts = append(parts, count(failed, "image n'a pas pu être lue", "images n'ont pas pu être lues"))
	}
	return strings.Join(parts, ", "), fresh > 0
}

func count(n int, one, many string) string {
	if n > 1 {
		return fmt.Sprintf("%d %s", n, many)
	}
	return fmt.Sprintf("%d %s", n, one)
}
