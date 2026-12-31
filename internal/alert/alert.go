// Package alert surveille l'infrastructure et prévient sur Discord.
package alert

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/discord"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyPlan    = "alerts.plan"
	keyWebhook = "alerts.webhook"
	keyMemory  = "alerts.memory"

	every     = 10 * time.Second
	calm      = time.Minute // un retour plus bref n'en est pas un
	missing   = 10 * time.Minute
	maxQueue  = 50
	diskAlert = 0.90
	diskCalm  = 0.85
)

// Choice choisit ce qui mérite une alerte.
type Choice struct {
	Service bool `json:"service"`
	Update  bool `json:"update"`
	Backup  bool `json:"backup"`
	// Night envoie aussi le bilan d'une nuit réussie.
	Night  bool `json:"night"`
	Server bool `json:"server"`
	// Task couvre les tâches planifiées et l'entretien fait par Nexora.
	Task bool `json:"task"`
	Disk bool `json:"disk"`
	// Delay est le nombre de minutes qu'une panne doit durer avant l'alerte.
	Delay int `json:"delay" minimum:"0" maximum:"60"`
}

// Report est ce que l'écran affiche. L'adresse du webhook n'en fait pas partie.
type Report struct {
	Plan  Choice `json:"plan"`
	Ready bool   `json:"ready"`
	// Problem est la raison du dernier envoi raté.
	Problem string     `json:"problem"`
	SentAt  *time.Time `json:"sentAt,omitempty"`
	Waiting int        `json:"waiting"`
}

type kind string

const (
	kindService kind = "service"
	kindUpdate  kind = "update"
	kindServer  kind = "server"
	kindTask    kind = "task"
	kindDisk    kind = "disk"
)

// trouble est un problème présent en ce moment.
type trouble struct {
	Kind kind
	bad  core.Notice
	// good annonce la fin. Vide : la fin ne s'annonce pas.
	good string
}

// incident suit un problème du premier signe au retour à la normale.
type incident struct {
	Kind  kind      `json:"kind"`
	Since time.Time `json:"since"`
	Told  bool      `json:"told"`
	Good  string    `json:"good"`
	// Clear est le moment où le problème a cessé d'être vu.
	Clear time.Time `json:"clear"`
}

// memory survit à un redémarrage de Nexora : une panne n'est annoncée qu'une fois.
type memory struct {
	Open    map[string]incident `json:"open"`
	Queue   []core.Notice       `json:"queue"`
	Problem string              `json:"problem"`
	SentAt  time.Time           `json:"sentAt"`
	// Halted est vrai si le webhook n'est plus valable.
	Halted bool `json:"halted"`
}

type Infra interface {
	View() state.View
	Metrics() state.Metrics
	Post(ctx context.Context, p core.Post) (core.Posted, error)
}

type Keeper struct {
	Store *store.Store
	Seal  *auth.Sealer
	Infra Infra

	mu      sync.Mutex
	mem     memory
	loaded  bool
	saved   string
	retry   time.Time
	fails   int
	sending sync.Mutex
}

func (k *Keeper) plan(ctx context.Context) (Choice, error) {
	p := Choice{Service: true, Update: true, Backup: true, Server: true, Task: true, Disk: true, Delay: 2}
	raw, err := k.Store.GetSetting(ctx, keyPlan)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(raw, &p)
}

func (k *Keeper) webhook(ctx context.Context) (string, error) {
	raw, err := k.Store.GetSetting(ctx, keyWebhook)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := k.Seal.Open(raw, keyWebhook)
	return string(plain), err
}

func (k *Keeper) Report(ctx context.Context) (Report, error) {
	p, err := k.plan(ctx)
	if err != nil {
		return Report{}, err
	}
	hook, err := k.webhook(ctx)
	if err != nil {
		return Report{}, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	out := Report{Plan: p, Ready: hook != "", Problem: k.mem.Problem, Waiting: len(k.mem.Queue)}
	if !k.mem.SentAt.IsZero() {
		at := k.mem.SentAt
		out.SentAt = &at
	}
	return out, nil
}

// Set enregistre les réglages. Une nouvelle adresse n'est gardée que si un
// message y arrive.
func (k *Keeper) Set(ctx context.Context, p Choice, hook string) error {
	if hook = strings.TrimSpace(hook); hook != "" {
		if !discord.Valid(hook) {
			return core.Refusal("Ce n'est pas l'adresse d'un webhook Discord. Elle commence par https://discord.com/api/webhooks/.")
		}
		if err := k.try(ctx, hook, "Alertes Nexora activées", "Les alertes choisies arriveront dans ce salon."); err != nil {
			return err
		}
		if err := k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyWebhook, Value: k.Seal.Seal([]byte(hook), keyWebhook)}); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyPlan, Value: raw})
}

// Test envoie un message d'essai à l'adresse enregistrée.
func (k *Keeper) Test(ctx context.Context) error {
	hook, err := k.webhook(ctx)
	if err != nil {
		return err
	}
	if hook == "" {
		return core.Refusal("Indiquez d'abord l'adresse du webhook.")
	}
	return k.try(ctx, hook, "Message d'essai", "Les alertes de Nexora arrivent bien ici.")
}

func (k *Keeper) try(ctx context.Context, hook, title, text string) error {
	k.sending.Lock()
	defer k.sending.Unlock()
	got, err := k.Infra.Post(ctx, core.Post{Webhook: hook, Notices: []core.Notice{{Title: title, Text: text, Tone: core.ToneGood, At: time.Now()}}})
	if err != nil {
		return err
	}
	if got.Problem != "" {
		return core.Refusal(got.Problem)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.mem.Problem, k.mem.Halted, k.mem.SentAt, k.retry, k.fails = "", false, time.Now(), time.Time{}, 0
	return nil
}

// Drop oublie l'adresse et les messages en attente.
func (k *Keeper) Drop(ctx context.Context) error {
	if err := k.Store.DeleteSetting(ctx, keyWebhook); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.mem.Queue, k.mem.Problem, k.mem.Halted = nil, "", false
	return nil
}

// Backup annonce une sauvegarde ou une restauration. good est vrai pour une
// nuit sans échec.
func (k *Keeper) Backup(ctx context.Context, title, text string, good bool) {
	p, err := k.plan(ctx)
	if err != nil || (good && !p.Night) || (!good && !p.Backup) {
		return
	}
	if hook, err := k.webhook(ctx); err != nil || hook == "" {
		return
	}
	tone := core.ToneBad
	if good {
		tone = core.ToneGood
	}
	k.tell(title, text, tone)
}

// Duty annonce un entretien raté ou une découverte.
func (k *Keeper) Duty(ctx context.Context, title, text string, good bool) {
	p, err := k.plan(ctx)
	if err != nil || good || !p.Task {
		return
	}
	if hook, err := k.webhook(ctx); err != nil || hook == "" {
		return
	}
	k.tell(title, text, core.ToneWarn)
}

// Deploy annonce une version qui attend un accord, ou un déploiement raté.
func (k *Keeper) Deploy(ctx context.Context, title, text string, good bool) {
	p, err := k.plan(ctx)
	if err != nil || !p.Update {
		return
	}
	if hook, err := k.webhook(ctx); err != nil || hook == "" {
		return
	}
	tone := core.ToneBad
	if good {
		tone = core.ToneGood
	}
	k.tell(title, text, tone)
}

func (k *Keeper) tell(title, text string, tone core.Tone) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.mem.push(core.Notice{Title: title, Text: text, Tone: tone, At: time.Now()})
}

func (m *memory) push(n core.Notice) {
	m.Queue = append(m.Queue, n)
	if over := len(m.Queue) - maxQueue; over > 0 {
		m.Queue = slices.Delete(m.Queue, 0, over)
	}
}

func (k *Keeper) Run(ctx context.Context) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := k.turn(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("alertes Discord", "erreur", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (k *Keeper) turn(ctx context.Context, now time.Time) error {
	if err := k.load(ctx); err != nil {
		return err
	}
	hook, err := k.webhook(ctx)
	if err != nil {
		return err
	}
	p, err := k.plan(ctx)
	if err != nil {
		return err
	}
	if view := k.Infra.View(); view.Ready && hook != "" {
		k.mu.Lock()
		found, alive := look(view, k.Infra.Metrics(), k.mem.Open, now)
		k.mem.step(p, found, alive, now)
		k.mu.Unlock()
	}
	if err := k.save(ctx); err != nil {
		return err
	}
	if hook == "" {
		return nil
	}
	k.deliver(ctx, hook, now)
	return k.save(ctx)
}

func (k *Keeper) load(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.loaded {
		return nil
	}
	raw, err := k.Store.GetSetting(ctx, keyMemory)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	queue := k.mem.Queue // arrivé avant la première lecture
	if err == nil {
		if err := json.Unmarshal(raw, &k.mem); err != nil {
			slog.Error("souvenir des alertes illisible", "erreur", err)
			k.mem = memory{}
		}
		k.mem.Queue = append(k.mem.Queue, queue...)
	}
	if k.mem.Open == nil {
		k.mem.Open = map[string]incident{}
	}
	k.loaded = true
	return nil
}

func (k *Keeper) save(ctx context.Context) error {
	k.mu.Lock()
	raw, err := json.Marshal(k.mem)
	same := string(raw) == k.saved
	k.mu.Unlock()
	if err != nil || same {
		return err
	}
	if err := k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyMemory, Value: raw}); err != nil {
		return err
	}
	k.mu.Lock()
	k.saved = string(raw)
	k.mu.Unlock()
	return nil
}

// look relève les problèmes du moment. alive dit si l'absence d'un problème
// veut dire qu'il est fini, ou que son sujet n'existe plus ou ne se voit pas.
func look(v state.View, m state.Metrics, open map[string]incident, now time.Time) (found map[string]trouble, alive func(key string) presence) {
	found, seen := map[string]trouble{}, map[string]bool{}
	add := func(key string, t trouble) { found[key] = t }
	if !v.Online {
		add("server/docker", trouble{kindServer, core.Notice{Title: "Nexora n'arrive plus à lire Docker", Text: cmp.Or(v.Problem, "L'agent ne répond plus.") + " Vos services continuent de tourner.", Tone: core.ToneBad}, "Nexora lit de nouveau Docker"})
	}
	seen["server/docker"] = true
	if v.Online {
		for _, n := range v.Nodes {
			key := "server/" + n.ID
			if seen[key] = true; !n.Ready {
				add(key, trouble{kindServer, core.Notice{Title: "Le serveur " + n.Name + " ne répond plus", Text: "Swarm déplace ses services vers les autres serveurs quand il le peut.", Tone: core.ToneBad}, "Le serveur " + n.Name + " répond de nouveau"})
			}
		}
		for _, s := range v.Services {
			key := "service/" + s.ID
			seen[key], seen["update/"+s.ID] = true, true
			switch s.State {
			case core.StateDown:
				add(key, trouble{kindService, core.Notice{Title: s.Name + " est en panne", Text: s.Issue, Tone: core.ToneBad}, s.Name + " fonctionne de nouveau"})
			case core.StateDegraded:
				text := s.Issue
				if s.Desired > 1 {
					text = strings.TrimSpace(fmt.Sprintf("%d répliques en marche sur %d. %s", s.Running, s.Desired, text))
				}
				add(key, trouble{kindService, core.Notice{Title: s.Name + " fonctionne mal", Text: cmp.Or(text, "Il redémarre en boucle."), Tone: core.ToneWarn}, s.Name + " fonctionne de nouveau"})
			}
			if t := s.Trial; t != nil {
				seen["trial/"+s.ID] = true
				if t.Halted != "" {
					add("trial/"+s.ID, trouble{kindUpdate, core.Notice{Title: "Nouvelle version de " + strings.TrimSuffix(s.Name, core.TrialSuffix) + " arrêtée", Text: "Raison : " + t.Halted + ".", Tone: core.ToneWarn}, ""})
				}
			}
			if s.Undone {
				add("update/"+s.ID, trouble{kindUpdate, core.Notice{Title: "Mise à jour de " + s.Name + " annulée", Text: s.Issue, Tone: core.ToneWarn}, ""})
			}
		}
		for _, s := range v.Tasks {
			key := "task/" + s.ID
			seen[key] = true
			// Pendant un nouveau passage, le verdict du précédent tient toujours.
			runs := slices.DeleteFunc(slices.Clone(s.Task.Runs), func(r core.TaskRun) bool { return r.State == "running" })
			if len(runs) > 0 && runs[0].State == "failed" {
				add(key, trouble{kindTask, core.Notice{Title: "La tâche " + s.Name + " a échoué", Text: runs[0].Reason, Tone: core.ToneBad}, "La tâche " + s.Name + " réussit de nouveau"})
			}
		}
		for _, n := range v.Nodes {
			u, ok := m.Nodes[n.ID]
			if !ok || u.DiskTotal <= 0 || now.Sub(m.At) > 5*time.Minute {
				continue
			}
			key, part := "disk/"+n.ID, float64(u.DiskUsed)/float64(u.DiskTotal)
			seen[key] = true
			limit := diskAlert
			if open[key].Told {
				limit = diskCalm
			}
			if part >= limit {
				add(key, trouble{kindDisk, core.Notice{Title: fmt.Sprintf("Disque de %s rempli à %d %%", n.Name, int(part*100)), Text: fmt.Sprintf("Il reste %.1f Go. Un disque plein arrête les bases de données et les sauvegardes.", float64(u.DiskTotal-u.DiskUsed)/1e9), Tone: core.ToneWarn}, "Le disque de " + n.Name + " a de nouveau de la place"})
			}
		}
	}
	return found, func(key string) presence {
		switch {
		case seen[key]:
			return present
		case v.Online && !strings.HasPrefix(key, "disk/"):
			return gone
		}
		return hidden
	}
}

type presence int

const (
	present presence = iota
	gone             // supprimé : plus rien à annoncer
	hidden           // illisible en ce moment : attendre
)

func (p Choice) wants(k kind) bool {
	switch k {
	case kindService:
		return p.Service
	case kindUpdate:
		return p.Update
	case kindServer:
		return p.Server
	case kindTask:
		return p.Task
	case kindDisk:
		return p.Disk
	}
	return false
}

// step fait vivre les incidents et range les messages à envoyer.
func (m *memory) step(p Choice, found map[string]trouble, alive func(string) presence, now time.Time) {
	for _, key := range slices.Sorted(maps.Keys(found)) {
		t := found[key]
		i, known := m.Open[key]
		if !known {
			i = incident{Kind: t.Kind, Since: now}
		}
		i.Clear, i.Good = time.Time{}, t.good
		wait := time.Duration(p.Delay) * time.Minute
		if t.Kind == kindUpdate || t.Kind == kindTask {
			wait = 0 // c'est déjà un verdict
		}
		if !i.Told && p.wants(t.Kind) && now.Sub(i.Since) >= wait {
			i.Told = true
			n := t.bad
			n.At = i.Since
			m.push(n)
		}
		m.Open[key] = i
	}
	for _, key := range slices.Sorted(maps.Keys(m.Open)) {
		if _, still := found[key]; still {
			continue
		}
		i := m.Open[key]
		switch alive(key) {
		case hidden:
			continue
		case gone:
			// Un service manque aussi le temps que son agent réponde de nouveau :
			// l'oublier trop vite ferait annoncer deux fois la même panne.
			if i.Clear.IsZero() {
				i.Clear = now
				m.Open[key] = i
			}
			if !i.Told || now.Sub(i.Clear) >= missing {
				delete(m.Open, key)
			}
			continue
		}
		if !i.Told {
			delete(m.Open, key)
			continue
		}
		if i.Clear.IsZero() {
			i.Clear = now
			m.Open[key] = i
		}
		if now.Sub(i.Clear) < calm {
			continue
		}
		if i.Good != "" && p.wants(i.Kind) {
			m.push(core.Notice{Title: i.Good, Text: "Le problème a duré " + length(i.Clear.Sub(i.Since)) + ".", Tone: core.ToneGood, At: i.Clear})
		}
		delete(m.Open, key)
	}
}

func length(d time.Duration) string {
	switch m := int(d.Round(time.Minute).Minutes()); {
	case m < 1:
		return "moins d'une minute"
	case m == 1:
		return "une minute"
	case m < 120:
		return fmt.Sprintf("%d minutes", m)
	case m < 48*60:
		return fmt.Sprintf("%d heures", m/60)
	default:
		return fmt.Sprintf("%d jours", m/60/24)
	}
}

// deliver envoie ce qui attend. Un échec garde les messages pour plus tard.
func (k *Keeper) deliver(ctx context.Context, hook string, now time.Time) {
	k.sending.Lock()
	defer k.sending.Unlock()
	for range maxQueue / discord.MaxNotices {
		k.mu.Lock()
		n := min(len(k.mem.Queue), discord.MaxNotices)
		batch := slices.Clone(k.mem.Queue[:n])
		stop := n == 0 || k.mem.Halted || now.Before(k.retry)
		k.mu.Unlock()
		if stop {
			return
		}
		got, err := k.Infra.Post(ctx, core.Post{Webhook: hook, Notices: batch})
		if err != nil {
			slog.Warn("envoyer une alerte", "erreur", err)
			got.Problem = "L'agent n'a pas pu envoyer le message."
		}
		k.mu.Lock()
		if k.mem.Problem = got.Problem; got.Problem != "" {
			k.fails++
			k.mem.Halted = got.Final
			wait := min(time.Duration(k.fails)*30*time.Second, 10*time.Minute)
			k.retry = time.Now().Add(max(wait, time.Duration(got.Wait)*time.Second))
			k.mu.Unlock()
			return
		}
		k.mem.SentAt, k.fails = time.Now(), 0
		// La file a pu être vidée, ou coupée par le début, pendant l'envoi.
		k.mem.Queue = slices.DeleteFunc(k.mem.Queue, func(x core.Notice) bool { return slices.Contains(batch, x) })
		k.mu.Unlock()
	}
}
