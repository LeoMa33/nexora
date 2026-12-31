// Package traffic garde en mémoire ce que la mesure du trafic a vu : le débit
// de chaque lien et les dernières requêtes. Rien n'est écrit sur le disque.
package traffic

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	rateOver  = time.Minute     // débit affiché
	trustOver = 5 * time.Minute // erreurs et durées
	requests  = 8000            // requêtes gardées
	failures  = 2000            // parmi elles, échecs gardés plus longtemps que le reste
	late      = 10 * time.Second
)

// Live est l'état du trafic, envoyé aux écrans ouverts.
type Live struct {
	// On est vrai quand la mesure envoie des résultats.
	On    bool        `json:"on"`
	At    time.Time   `json:"at"`
	Links []LinkUsage `json:"links"`
	// Fresh liste les requêtes HTTP qui viennent de passer, si elles sont peu nombreuses.
	Fresh []core.Request `json:"fresh"`
	// Kept est la part des requêtes gardées en détail.
	Kept float64 `json:"kept"`
	Lost int     `json:"lost"`
}

// LinkUsage résume un lien. From ou To est vide pour l'extérieur.
type LinkUsage struct {
	From     string        `json:"from"`
	To       string        `json:"to"`
	Port     int           `json:"port"`
	Host     string        `json:"host,omitempty"`
	Protocol core.Protocol `json:"protocol" enum:"http,postgres,mysql,redis,"`
	// PerMinute compte les requêtes de la dernière minute, Bytes les octets par seconde.
	PerMinute float64 `json:"perMinute"`
	Bytes     float64 `json:"bytes"`
	// Opened compte les connexions de la dernière minute.
	Opened int `json:"opened"`
	// Requests, Errors, Median et Slow portent sur les 5 dernières minutes.
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	Median   float64 `json:"median"` // en millisecondes
	Slow     float64 `json:"slow"`   // 95 % des requêtes vont plus vite
}

// Row est une requête entrante, avec les services qu'elle a traversés.
type Row struct {
	core.Request
	Route []string `json:"route"`
	Steps int      `json:"steps"`
}

// Trail est le parcours complet d'une requête, dans l'ordre.
type Trail struct {
	Request core.Request   `json:"request"`
	Steps   []core.Request `json:"steps"`
}

type key struct {
	from, to string
	port     int
	host     string
	proto    core.Protocol
}

type pair struct{ from, to string }

type tick struct {
	at      time.Time
	seconds float64
	flows   map[key]core.Flow
}

type Book struct {
	mu    sync.Mutex
	ticks []tick
	list  []core.Request // de la plus ancienne à la plus récente
	bad   int
	seen  map[pair]int // liens vus servir, avec leur port
	kept  float64
	lost  int
	fresh []core.Request
	last  time.Time
}

func New() *Book { return &Book{seen: map[pair]int{}, kept: 1} }

// Add range une mesure. Il rend vrai si un lien encore jamais vu a servi.
func (b *Book) Add(t core.Traffic, now time.Time) (news bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := tick{at: now, seconds: t.Seconds, flows: map[key]core.Flow{}}
	for _, f := range t.Flows {
		id := key{f.From, f.To, f.Port, f.Host, f.Protocol}
		k.flows[id] = add(k.flows[id], f)
		if f.From != "" && f.To != "" && (f.Requests > 0 || f.Received > 0) {
			p := pair{f.From, f.To}
			if _, ok := b.seen[p]; !ok {
				b.seen[p], news = f.Port, true
			}
		}
	}
	b.ticks = append(b.ticks, k)
	b.trim(now)
	b.kept, b.lost, b.last = t.Kept, t.Lost, now
	b.fresh = slices.DeleteFunc(slices.Clone(t.Requests), func(r core.Request) bool { return r.Protocol != core.ProtoHTTP })
	b.list = append(b.list, t.Requests...)
	for _, r := range t.Requests {
		if r.Failed {
			b.bad++
		}
	}
	b.shed()
	return news
}

func (b *Book) trim(now time.Time) {
	b.ticks = slices.DeleteFunc(b.ticks, func(t tick) bool { return now.Sub(t.at) > trustOver })
}

// shed oublie les plus anciennes requêtes. Un échec part en dernier.
func (b *Book) shed() {
	over := len(b.list) - requests
	if over <= 0 {
		return
	}
	b.list = slices.DeleteFunc(b.list, func(r core.Request) bool {
		if over <= 0 || (r.Failed && b.bad <= failures) {
			return false
		}
		over--
		if r.Failed {
			b.bad--
		}
		return true
	})
}

func add(a, f core.Flow) core.Flow {
	a.Opened += f.Opened
	a.Sent += f.Sent
	a.Received += f.Received
	a.Requests += f.Requests
	a.Errors += f.Errors
	a.Public += f.Public
	if len(f.Delays) > 0 {
		sum := make([]int, core.DelaySlots)
		copy(sum, a.Delays)
		for i := range min(len(f.Delays), core.DelaySlots) {
			sum[i] += f.Delays[i]
		}
		a.Delays = sum
	}
	return a
}

// Links rend les liens vus servir. Un lien le reste : une tâche de nuit ne
// disparaît pas de la carte pendant la journée.
func (b *Book) Links() map[[2]string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[[2]string]int, len(b.seen))
	for p, port := range b.seen {
		out[[2]string{p.from, p.to}] = port
	}
	return out
}

// Health compte les requêtes reçues par un service depuis un moment, et ses échecs.
func (b *Book) Health(to string, since time.Time) (requests, errors int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.ticks {
		if t.at.Before(since) {
			continue
		}
		for id, f := range t.flows {
			if id.to == to {
				requests, errors = requests+f.Requests, errors+f.Errors
			}
		}
	}
	return requests, errors
}

// Live résume le trafic. now juge aussi si la mesure répond encore.
func (b *Book) Live(now time.Time) Live {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.trim(now)
	out := Live{On: !b.last.IsZero() && now.Sub(b.last) < 10*time.Second, At: now, Links: []LinkUsage{}, Fresh: []core.Request{}, Kept: b.kept, Lost: b.lost}
	if len(b.fresh) <= 60 && b.kept == 1 {
		out.Fresh = slices.Clone(b.fresh)
	}
	if out.Fresh == nil {
		out.Fresh = []core.Request{}
	}
	near, all, first := map[key]core.Flow{}, map[key]core.Flow{}, now
	public := map[string]core.Flow{} // ce que chaque proxy a relayé
	plain := map[string]core.Flow{}  // ce qu'il a reçu en clair, déjà compté
	for _, t := range b.ticks {
		recent := now.Sub(t.at) <= rateOver
		if recent {
			first = minTime(first, t.at.Add(-time.Duration(t.seconds*float64(time.Second))))
		}
		for id, f := range t.flows {
			all[id] = add(all[id], f)
			if recent {
				near[id] = add(near[id], f)
			}
			if id.from == "" {
				p := plain[id.to]
				p.Requests += f.Requests
				if recent {
					p.Public += f.Requests
				}
				plain[id.to] = p
			}
			if f.Public > 0 {
				p := public[id.from]
				p.Requests += f.Public
				if recent {
					p.Public += f.Public
				}
				public[id.from] = p
			}
		}
	}
	seconds := min(max(now.Sub(first), 2*time.Second), rateOver).Seconds()
	for id, f := range all {
		n := near[id]
		u := LinkUsage{
			From: id.from, To: id.to, Port: id.port, Host: id.host, Protocol: id.proto,
			PerMinute: float64(n.Requests) / seconds * 60, Bytes: float64(n.Sent+n.Received) / seconds, Opened: n.Opened,
			Requests: f.Requests, Errors: f.Errors, Median: quantile(f.Delays, .5), Slow: quantile(f.Delays, .95),
		}
		// Les visiteurs arrivent chiffrés : leurs requêtes se comptent à la sortie du proxy.
		if p, ok := public[id.to]; ok && id.from == "" && id.proto == core.ProtoOther && f.Opened > 0 {
			seen := plain[id.to]
			u.PerMinute, u.Requests = float64(max(0, p.Public-seen.Public))/seconds*60, max(0, p.Requests-seen.Requests)
			delete(public, id.to)
		}
		out.Links = append(out.Links, u)
	}
	slices.SortFunc(out.Links, func(a, b LinkUsage) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Protocol, b.Protocol))
	})
	return out
}

// quantile estime une durée depuis la répartition.
func quantile(slots []int, q float64) float64 {
	total := 0
	for _, n := range slots {
		total += n
	}
	if total == 0 {
		return 0
	}
	want, seen := q*float64(total), 0.0
	for i, n := range slots {
		if n > 0 && seen+float64(n) >= want {
			low, high := 0.0, float64(int(1)<<i)
			if i > 0 {
				low = high / 2
			}
			return low + (high-low)*(want-seen)/float64(n)
		}
		seen += float64(n)
	}
	return float64(int(1) << (len(slots) - 1))
}

// Filter choisit les requêtes à montrer.
type Filter struct {
	Text    string
	Service string // n'importe où dans le parcours
	Failed  bool
	Limit   int
}

// Rows liste les requêtes entrantes, la plus récente d'abord.
func (b *Book) Rows(f Filter, now time.Time) []Row {
	b.mu.Lock()
	defer b.mu.Unlock()
	under, known := b.tree()
	out := []Row{}
	text := strings.ToLower(f.Text)
	for i := len(b.list) - 1; i >= 0 && len(out) < f.Limit; i-- {
		r := b.list[i]
		if r.Protocol != core.ProtoHTTP {
			continue
		}
		if r.Parent != "" && (known[r.Parent] || now.Sub(end(r)) < late) {
			continue // elle fait partie d'une autre, peut-être pas encore finie
		}
		steps := walk(r, under)
		row := Row{Request: r, Steps: len(steps), Route: []string{}}
		pass := func(id string) {
			if len(row.Route) == 0 || !slices.Contains(row.Route, id) {
				row.Route = append(row.Route, id)
			}
		}
		if r.Public && r.From != "" {
			pass("")
		}
		failed := false
		for _, s := range steps {
			pass(s.From)
			pass(s.To)
			failed = failed || s.Failed
		}
		switch {
		case f.Failed && !failed:
		case f.Service != "" && !slices.Contains(row.Route, f.Service):
		case text != "" && !strings.Contains(strings.ToLower(r.Method+" "+r.Host+r.Path), text):
		default:
			out = append(out, row)
		}
	}
	return out
}

// Trail rend le parcours d'une requête.
func (b *Book) Trail(id string) (Trail, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	under, _ := b.tree()
	i := slices.IndexFunc(b.list, func(r core.Request) bool { return r.ID == id })
	if i < 0 {
		return Trail{}, false
	}
	return Trail{Request: b.list[i], Steps: walk(b.list[i], under)}, true
}

func (b *Book) tree() (under map[string][]core.Request, known map[string]bool) {
	under, known = map[string][]core.Request{}, make(map[string]bool, len(b.list))
	for _, r := range b.list {
		known[r.ID] = true
		if r.Parent != "" {
			under[r.Parent] = append(under[r.Parent], r)
		}
	}
	return under, known
}

func walk(r core.Request, under map[string][]core.Request) []core.Request {
	out := []core.Request{r}
	next := slices.Clone(under[r.ID])
	slices.SortStableFunc(next, func(a, b core.Request) int { return a.At.Compare(b.At) })
	for _, c := range next {
		if len(out) > 300 {
			break
		}
		out = append(out, walk(c, under)...)
	}
	return out
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func end(r core.Request) time.Time {
	return r.At.Add(time.Duration(r.Took * float64(time.Millisecond)))
}

// Clear oublie tout, quand la mesure est arrêtée.
func (b *Book) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ticks, b.list, b.bad, b.fresh, b.last = nil, nil, 0, nil, time.Time{}
	b.seen = map[pair]int{}
}
