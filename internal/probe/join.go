package probe

import (
	"cmp"
	"hash/fnv"
	"math/bits"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	settle  = time.Second     // laisse arriver les requêtes parentes, lues dans un autre conteneur
	keep    = 5 * time.Second // garde une requête finie pour lui rattacher les suivantes
	stale   = 5 * time.Minute // une requête sans réponse est abandonnée
	hopSlow = 50 * time.Millisecond
	budget  = 300 // requêtes détaillées par envoi
	perCall = 40  // requêtes gardées sous une même parente
)

// space est un conteneur : ce qu'il est, et ses adresses.
type space struct {
	ref   string
	addrs []netip.Addr
	relay bool
}

// joiner relie les requêtes entre elles et les compte.
type joiner struct {
	mu     sync.Mutex
	boot   uint64
	next   uint64
	open_  map[*call]struct{}
	closed []*call // finies, pas encore rattachées
	recent []*call // rattachées, encore utiles comme parentes
	spaces map[uint64]space
	host   []netip.Addr // adresses du serveur lui-même
	// real retrouve l'appelant quand une adresse a été remplacée en route.
	real map[tallyKey]uint64
}

func newJoiner() *joiner {
	return &joiner{boot: uint64(time.Now().UnixNano()), open_: map[*call]struct{}{}, spaces: map[uint64]space{}, real: map[tallyKey]uint64{}}
}

func (j *joiner) open(c *call) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.next++
	c.id = j.next
	if len(j.open_) < 50000 {
		j.open_[c] = struct{}{}
	}
}

func (j *joiner) close(c *call) {
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.open_, c)
	if len(j.closed) < 200000 {
		j.closed = append(j.closed, c)
	}
}

func (j *joiner) know(spaces map[uint64]space, host []netip.Addr) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.spaces, j.host = spaces, host
}

type flowID struct {
	from, to uint64
	port     uint16
	host     string
	proto    core.Protocol
}

// report rattache ce qui est fini, et rend ce qui s'est passé.
func (j *joiner) report(now time.Time, counts []map[tallyKey]*tally) ([]core.Flow, []core.Request, float64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	owner := map[netip.Addr]uint64{}
	for id, s := range j.spaces {
		for _, a := range s.addrs {
			if s.relay {
				continue // une adresse de passage ne dit pas qui appelle
			}
			if _, twice := owner[a]; twice {
				owner[a] = 0 // adresse partagée par plusieurs copies : elle ne désigne personne
			} else {
				owner[a] = id
			}
		}
	}
	for c := range j.open_ {
		if now.Sub(c.last) > stale {
			delete(j.open_, c)
		}
	}
	var ready []*call
	j.closed = slices.DeleteFunc(j.closed, func(c *call) bool {
		if now.Sub(c.last) < settle {
			return false
		}
		ready = append(ready, c)
		return true
	})
	slices.SortFunc(ready, func(a, b *call) int { return cmp.Or(a.start.Compare(b.start), cmp.Compare(a.id, b.id)) })

	// Les requêtes que chaque conteneur traite, et celles qu'il envoie.
	serving, sending := map[uint64][]*call{}, map[hopKey][]*call{}
	sort := func(c *call) {
		if j.spaces[c.space].relay {
			return
		}
		if c.out {
			sending[hop(c)] = append(sending[hop(c)], c)
		} else if c.proto == core.ProtoHTTP {
			serving[c.space] = append(serving[c.space], c)
		}
	}
	for c := range j.open_ {
		sort(c)
	}
	for _, c := range j.recent {
		sort(c)
	}
	for _, c := range ready {
		sort(c)
	}
	for _, list := range serving {
		slices.SortFunc(list, func(a, b *call) int { return a.start.Compare(b.start) })
	}

	flows := map[flowID]*core.Flow{}
	at := func(k flowID) *core.Flow {
		f := flows[k]
		if f == nil {
			f = &core.Flow{Port: int(k.port), Host: k.host, Protocol: k.proto, From: j.spaces[k.from].ref, To: j.spaces[k.to].ref}
			flows[k] = f
		}
		return f
	}
	var kept []*call
	for _, c := range ready {
		if c.out || c.asked.check || j.spaces[c.space].relay {
			continue
		}
		c.from = owner[c.client]
		if c.from == 0 {
			c.from = passed(c, sending[hop(c)])
			if c.from != 0 {
				if len(j.real) > 5000 {
					clear(j.real)
				}
				j.real[tallyKey{c.space, false, c.client, c.server}] = c.from
			}
		}
		if c.from != 0 && c.from != c.space {
			c.parent, c.guess = parentOf(c, serving[c.from])
		}
		f := at(flowID{c.from, c.space, c.server.Port(), "", c.proto})
		f.Requests++
		if c.asked.public {
			f.Public++
		}
		if c.failed {
			f.Errors++
		}
		if f.Delays == nil {
			f.Delays = make([]int, core.DelaySlots)
		}
		f.Delays[slot(c.last.Sub(c.start))]++
		if c.proto == core.ProtoHTTP || c.parent != 0 {
			kept = append(kept, c)
		}
	}
	for _, m := range counts {
		for k, t := range m {
			if j.spaces[k.space].relay {
				continue
			}
			var id flowID
			if k.out {
				// Vu aussi par le destinataire s'il est ici : ne compter que l'extérieur.
				if owner[k.server.Addr()] != 0 || !public(k.server.Addr()) || slices.Contains(j.host, k.server.Addr()) {
					continue
				}
				host := t.host
				if host == "" {
					host = k.server.Addr().String()
				}
				id = flowID{k.space, 0, k.server.Port(), host, t.proto}
			} else {
				from := owner[k.client]
				if from == 0 {
					from = j.real[k]
				}
				id = flowID{from, k.space, k.server.Port(), "", t.proto}
			}
			f := at(id)
			f.Opened += t.opened
			f.Sent += t.sent
			f.Received += t.received
		}
	}
	j.recent = slices.DeleteFunc(append(j.recent, ready...), func(c *call) bool { return now.Sub(c.last) > keep })

	out := make([]core.Flow, 0, len(flows))
	for _, f := range flows {
		if f.From != f.To {
			out = append(out, *f)
		}
	}
	slices.SortFunc(out, func(a, b core.Flow) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Protocol, b.Protocol))
	})
	list, share := j.sample(kept)
	return out, list, share
}

type hopKey struct{ method, path, host string }

func hop(c *call) hopKey { return hopKey{c.asked.method, c.asked.path, c.asked.host} }

// passed cherche qui a envoyé cette requête, quand son adresse a été remplacée
// en route : la même est partie d'un conteneur juste avant.
func passed(c *call, sent []*call) uint64 {
	var best *call
	for _, s := range sent {
		late := c.start.Sub(s.start)
		if s.known || s.space == c.space || late < 0 || late > hopSlow {
			continue
		}
		if best == nil || s.start.After(best.start) {
			best = s
		}
	}
	if best == nil {
		return 0
	}
	best.known = true // une requête partie n'arrive qu'une fois
	return best.space
}

// parentOf cherche, parmi ce que l'appelant traitait à cet instant, ce qui a
// provoqué cette requête.
func parentOf(c *call, serving []*call) (id uint64, guess bool) {
	end, _ := slices.BinarySearchFunc(serving, c.start, func(s *call, t time.Time) int {
		if s.start.After(t) {
			return 1
		}
		return -1
	})
	var best *call
	found := 0
	for i := end - 1; i >= 0 && end-i <= 500; i-- {
		s := serving[i]
		if s == c || (s.done && s.last.Before(c.start)) {
			continue
		}
		if c.asked.trace != "" && s.asked.trace == c.asked.trace {
			return s.id, false
		}
		if found++; best == nil || !s.first.IsZero() && best.first.Before(c.start) && !best.first.IsZero() {
			best = s
		}
	}
	if best == nil {
		return 0, false
	}
	return best.id, found > 1
}

// sample garde toutes les requêtes tant qu'elles sont peu nombreuses. Au-delà,
// il garde les échecs et une part du reste, sans séparer une requête de ses suites.
func (j *joiner) sample(list []*call) ([]core.Request, float64) {
	parents := map[uint64]*call{}
	for _, l := range [][]*call{j.recent, list} {
		for _, c := range l {
			parents[c.id] = c
		}
	}
	for c := range j.open_ {
		parents[c.id] = c
	}
	root := func(c *call) uint64 {
		for range 20 {
			p := parents[c.parent]
			if c.parent == 0 || p == nil {
				break
			}
			c = p
		}
		return c.id
	}
	share := min(1, float64(budget)/float64(max(1, len(list))))
	out, errors, under := []core.Request{}, 0, map[uint64]int{}
	for _, c := range list {
		lucky := share == 1 || float64(scatter(root(c))%1000) < share*1000
		if !lucky && c.failed && errors < budget {
			errors++
			lucky = true
		}
		if c.parent != 0 {
			if under[c.parent]++; under[c.parent] > perCall {
				continue
			}
		}
		if !lucky {
			continue
		}
		r := core.Request{
			ID: j.name(c.id), Guess: c.guess, From: j.spaces[c.from].ref, To: j.spaces[c.space].ref, Port: int(c.server.Port()),
			Protocol: c.proto, Method: c.asked.method, Path: c.asked.path, Host: c.asked.host, Code: c.code, Failed: c.failed,
			At: c.start, Took: float64(c.last.Sub(c.start).Microseconds()) / 1000, Public: c.asked.public,
		}
		if c.parent != 0 {
			r.Parent = j.name(c.parent)
		}
		out = append(out, r)
	}
	return out, share
}

// name reste unique même si la mesure redémarre.
func (j *joiner) name(id uint64) string { return strconv.FormatUint(j.boot+id, 36) }

func scatter(id uint64) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strconv.FormatUint(id, 36)))
	return h.Sum32()
}

func slot(d time.Duration) int {
	return min(bits.Len64(uint64(max(0, d.Milliseconds()))), core.DelaySlots-1)
}

func public(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}
