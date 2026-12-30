// Package history garde les mesures et les événements plus longtemps que la
// mémoire du serveur.
package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyMemory = "history.memory"

	every      = 10 * time.Second
	slot       = 10 * time.Minute
	keepPoints = 31 * 24 * time.Hour
	keepEvents = 90 * 24 * time.Hour
	keepActs   = 366 * 24 * time.Hour
	// Des arrêts qui se suivent de près forment un seul événement.
	burst = time.Hour
)

// Span est une durée proposée à l'écran, avec l'écart entre deux points.
type Span string

var spans = map[Span]struct{ length, step time.Duration }{
	"jour":    {24 * time.Hour, slot},
	"semaine": {7 * 24 * time.Hour, time.Hour},
	"mois":    {30 * 24 * time.Hour, 4 * time.Hour},
}

// Trend est une suite de mesures. Un trou veut dire que Nexora ne tournait pas.
type Trend struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Step   int       `json:"step"`
	Points []Measure `json:"points"`
}

// Measure est la moyenne d'un intervalle, avec ses pics.
type Measure struct {
	At        time.Time `json:"at"`
	CPU       float64   `json:"cpu"`
	CPUMax    float64   `json:"cpuMax"`
	Memory    float64   `json:"memory"`
	MemoryMax float64   `json:"memoryMax"`
	Rx        float64   `json:"rx"`
	Tx        float64   `json:"tx"`
	Disk      float64   `json:"disk"`
}

// Event est ce qui est arrivé à un service ou à un serveur.
type Event struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	LastAt time.Time `json:"lastAt"`
	// Count dépasse 1 quand le même incident s'est répété.
	Count int    `json:"count"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Tone  string `json:"tone" enum:"good,warn,bad,idle"`
	Text  string `json:"text"`
}

type Infra interface {
	View() state.View
	Metrics() state.Metrics
}

type Keeper struct {
	Store *store.Store
	Infra Infra

	seen  time.Time // dernière mesure prise en compte
	slot  int64
	sums  map[string]*sum
	flush time.Time
	past  memory
	ready bool
	saved string
}

type sum struct {
	n                     float64
	cpu, mem, rx, tx      float64
	cpuMax, memMax, stock float64
}

// ServiceSubject désigne un service par son nom : son identifiant change quand
// sa stack est déployée de nouveau.
func ServiceSubject(s core.Service) string { return string(s.Orchestrator) + "/" + s.Name }

func NodeSubject(id string) string { return "serveur/" + id }

func (k *Keeper) Trend(ctx context.Context, subject string, span Span) (Trend, error) {
	s, ok := spans[span]
	if !ok {
		return Trend{}, core.Refusal("Cette durée n'existe pas.")
	}
	now := time.Now()
	out := Trend{From: now.Add(-s.length), To: now, Step: int(s.step.Seconds()), Points: []Measure{}}
	rows, err := k.Store.ListSamples(ctx, db.ListSamplesParams{Step: int64(out.Step), Subject: subject, Since: out.From.Unix()})
	for _, r := range rows {
		out.Points = append(out.Points, Measure{time.Unix(r.Slot, 0), r.Cpu, r.CpuMax, r.Memory, r.MemoryMax, r.Rx, r.Tx, r.Disk})
	}
	return out, err
}

// Events donne les derniers événements, de tout le monde si subject est vide.
func (k *Keeper) Events(ctx context.Context, subject string) ([]Event, error) {
	var rows []db.Event
	var err error
	if subject == "" {
		rows, err = k.Store.ListEvents(ctx, 500)
	} else {
		rows, err = k.Store.ListEventsOf(ctx, db.ListEventsOfParams{Subject: subject, Limit: 100})
	}
	out := []Event{}
	for _, r := range rows {
		out = append(out, Event{r.ID, time.Unix(r.At, 0), time.Unix(r.LastAt, 0), int(r.Count), r.Name, r.Kind, r.Tone, r.Text})
	}
	return out, err
}

func (k *Keeper) Run(ctx context.Context) {
	tick, clean := time.NewTicker(every), time.NewTicker(6*time.Hour)
	defer tick.Stop()
	defer clean.Stop()
	k.tidy(ctx)
	for {
		if err := k.turn(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("garder l'historique", "erreur", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-clean.C:
			k.tidy(ctx)
		case <-tick.C:
		}
	}
}

func (k *Keeper) tidy(ctx context.Context) {
	now := time.Now()
	err := errors.Join(k.Store.DropOldSamples(ctx, now.Add(-keepPoints).Unix()),
		k.Store.DropOldEvents(ctx, now.Add(-keepEvents).Unix()), k.Store.DropOldJournal(ctx, now.Add(-keepActs).Unix()))
	if err != nil && ctx.Err() == nil {
		slog.Warn("oublier le vieil historique", "erreur", err)
	}
}

func (k *Keeper) turn(ctx context.Context, now time.Time) error {
	return errors.Join(k.measure(ctx, k.Infra.Metrics(), now), k.notice(ctx, k.Infra.View(), now))
}

// measure cumule les mesures, et écrit la moyenne en cours chaque minute.
func (k *Keeper) measure(ctx context.Context, m state.Metrics, now time.Time) error {
	if m.At.IsZero() || !m.At.After(k.seen) || now.Sub(m.At) > time.Minute {
		return nil
	}
	k.seen = m.At
	if at := m.At.Unix() / int64(slot.Seconds()) * int64(slot.Seconds()); at != k.slot {
		if err := k.write(ctx); err != nil {
			return err
		}
		k.slot, k.sums = at, map[string]*sum{}
	}
	of := func(subject string) *sum {
		s := k.sums[subject]
		if s == nil {
			s = &sum{}
			k.sums[subject] = s
		}
		s.n++
		return s
	}
	for id, u := range m.Nodes {
		of(NodeSubject(id)).add(u.CPU, float64(u.MemoryUsed), 0, 0, float64(u.DiskUsed))
	}
	for _, s := range k.Infra.View().Services {
		if u, ok := m.Services[s.ID]; ok {
			of(ServiceSubject(s)).add(u.CPU, float64(u.Memory), u.RxRate, u.TxRate, 0)
		}
	}
	if now.Sub(k.flush) < time.Minute {
		return nil
	}
	k.flush = now
	return k.write(ctx)
}

func (s *sum) add(cpu, mem, rx, tx, stock float64) {
	s.cpu, s.mem, s.rx, s.tx = s.cpu+cpu, s.mem+mem, s.rx+rx, s.tx+tx
	s.cpuMax, s.memMax, s.stock = max(s.cpuMax, cpu), max(s.memMax, mem), stock
}

func (k *Keeper) write(ctx context.Context) error {
	if len(k.sums) == 0 {
		return nil
	}
	return k.Store.Tx(ctx, func(q *db.Queries) error {
		for subject, s := range k.sums {
			if err := q.SaveSample(ctx, db.SaveSampleParams{Subject: subject, At: k.slot, Cpu: s.cpu / s.n, CpuMax: s.cpuMax,
				Memory: s.mem / s.n, MemoryMax: s.memMax, Rx: s.rx / s.n, Tx: s.tx / s.n, Disk: s.stock}); err != nil {
				return err
			}
		}
		return nil
	})
}

// notice écrit ce qui a changé depuis le passage précédent, même si Nexora
// s'est arrêté entre les deux.
func (k *Keeper) notice(ctx context.Context, v state.View, now time.Time) error {
	if !v.Ready {
		return nil
	}
	if !k.ready {
		raw, err := k.Store.GetSetting(ctx, keyMemory)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if err := json.Unmarshal(raw, &k.past); err != nil {
				slog.Error("souvenir de l'historique illisible", "erreur", err)
				k.past = memory{}
			}
		}
		k.ready = true
	}
	found := k.past.compare(v, now)
	raw, err := json.Marshal(k.past)
	if err != nil || (len(found) == 0 && string(raw) == k.saved) {
		return err
	}
	err = k.Store.Tx(ctx, func(q *db.Queries) error {
		for _, e := range found {
			if err := record(ctx, q, e); err != nil {
				return err
			}
		}
		return q.SaveSetting(ctx, db.SaveSettingParams{Name: keyMemory, Value: raw})
	})
	if err != nil {
		k.ready = false // reprendre du dernier souvenir écrit
		return err
	}
	k.saved = string(raw)
	return nil
}

func record(ctx context.Context, q *db.Queries, e found) error {
	if e.kind == kindCrash || e.kind == kindTask {
		last, err := q.LastEvent(ctx, db.LastEventParams{Subject: e.subject, Kind: e.kind})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && e.at.Sub(time.Unix(last.LastAt, 0)) < burst {
			return q.RepeatEvent(ctx, db.RepeatEventParams{LastAt: max(e.at.Unix(), last.LastAt), Count: int64(e.count), Text: e.text, ID: last.ID})
		}
	}
	return q.AddEvent(ctx, db.AddEventParams{At: e.at.Unix(), LastAt: e.at.Unix(), Count: int64(max(e.count, 1)),
		Subject: e.subject, Name: e.name, Kind: e.kind, Tone: e.tone, Text: e.text})
}
