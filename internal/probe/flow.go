package probe

import (
	"net/netip"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	flowIdle = 10 * time.Minute // une connexion muette est oubliée
	bodyIdle = 2 * time.Second  // une réponse sans taille annoncée est finie après ce silence
	maxFlows = 20000            // par conteneur
)

// call est une requête, du premier octet demandé au dernier reçu.
type call struct {
	space  uint64 // conteneur qui l'a reçue, ou envoyée si out
	client netip.Addr
	server netip.AddrPort
	out    bool
	proto  core.Protocol
	asked  asked
	code   int
	failed bool
	start  time.Time
	first  time.Time // début de la réponse
	last   time.Time
	done   bool
	// links est rempli par join.
	id, parent uint64
	from       uint64
	known      bool // from est sûr
	guess      bool
}

type flowKey struct{ client, server netip.AddrPort }

// flow est une connexion vue depuis un conteneur.
type flow struct {
	out   bool // le conteneur est l'appelant
	proto core.Protocol
	mute  bool // chiffrée, ou protocole inconnu
	seen  time.Time
	now   *call
	ends  uint32 // numéro du dernier octet attendu
	sized bool
	names map[string]string
	ready string // ordre MySQL en cours de préparation
	host  string
}

// tally cumule les octets d'une connexion jusqu'au prochain envoi.
type tally struct {
	opened         int
	sent, received int64
	proto          core.Protocol
	host           string
}

type tallyKey struct {
	space  uint64
	out    bool
	client netip.Addr
	server netip.AddrPort
}

// sink reçoit ce que les conteneurs échangent.
type sink interface {
	open(*call)
	close(*call)
}

// watcher suit les connexions d'un conteneur.
type watcher struct {
	space uint64
	flows map[flowKey]*flow
	count map[tallyKey]*tally
	to    sink
}

func newWatcher(space uint64, to sink) *watcher {
	return &watcher{space: space, flows: map[flowKey]*flow{}, count: map[tallyKey]*tally{}, to: to}
}

func (w *watcher) take(p packet) {
	key, back := flowKey{p.src, p.dst}, false
	f := w.flows[key]
	if f == nil {
		if f = w.flows[flowKey{p.dst, p.src}]; f != nil {
			key, back = flowKey{p.dst, p.src}, true
		}
	}
	if f != nil && p.flags&(flagSYN|flagACK) == flagSYN && !back {
		w.drop(key, f, p.at) // même port repris par une nouvelle connexion
		f = nil
	}
	if f == nil {
		var ok bool
		if key, back, ok = orient(p); !ok || len(w.flows) >= maxFlows {
			return
		}
		f = &flow{out: p.out != back}
		w.flows[key] = f
	}
	f.seen = p.at
	t := w.tally(key, f)
	if p.flags&(flagSYN|flagACK) == flagSYN {
		t.opened++
	}
	if back {
		t.received += int64(p.size)
	} else {
		t.sent += int64(p.size)
	}
	if len(p.data) > 0 && !f.mute {
		if back {
			w.answer(key, f, p)
		} else {
			w.ask(key, f, p)
		}
	}
	t.proto, t.host = f.proto, f.host
	if p.flags&(flagFIN|flagRST) != 0 {
		w.drop(key, f, p.at)
	}
}

// orient dit qui appelle qui. Une connexion ouverte avant la mesure se reconnaît
// à sa première demande, ou à défaut au port le plus petit.
func orient(p packet) (key flowKey, back, ok bool) {
	ahead, behind := flowKey{p.src, p.dst}, flowKey{p.dst, p.src}
	switch {
	case p.flags&flagSYN != 0:
		if p.flags&flagACK != 0 {
			return behind, true, true
		}
		return ahead, false, true
	case p.size == 0:
		return key, false, false // fin d'une connexion inconnue
	case isRequest(p.data) || redisCall(p.data) != "":
		return ahead, false, true
	case len(p.data) > 7 && string(p.data[:7]) == "HTTP/1.":
		return behind, true, true
	case p.src.Port() < p.dst.Port():
		return behind, true, true
	}
	return ahead, false, true
}

func (w *watcher) tally(key flowKey, f *flow) *tally {
	k := tallyKey{w.space, f.out, key.client.Addr(), key.server}
	t := w.count[k]
	if t == nil {
		t = &tally{}
		w.count[k] = t
	}
	return t
}

func (w *watcher) ask(key flowKey, f *flow, p packet) {
	if f.now != nil && f.now.done {
		f.now = nil
	}
	if f.proto == core.ProtoOther {
		switch {
		case isRequest(p.data):
			f.proto = core.ProtoHTTP
		case len(p.data) > 5 && p.data[0] == 22 && p.data[1] == 3:
			f.mute, f.host = true, helloName(p.data)
			return
		case redisCall(p.data) != "":
			f.proto = core.ProtoRedis
		case isPostgresStart(p.data) || key.server.Port() == 5432:
			f.proto = core.ProtoPostgres
		case key.server.Port() == 3306:
			f.proto = core.ProtoMySQL
		default:
			return
		}
	}
	var a asked
	switch f.proto {
	case core.ProtoHTTP:
		if !isRequest(p.data) || (f.now != nil && f.now.first.IsZero()) {
			return // suite d'un envoi
		}
		var ok bool
		if a, ok = readRequest(p.data); !ok {
			return
		}
	case core.ProtoPostgres:
		if p.data[0] == 22 {
			f.mute = true
			return
		}
		if f.names == nil {
			f.names = map[string]string{}
		}
		if isPostgresStart(p.data) {
			return
		}
		sql, ok := postgresCall(p.data, f.names)
		if !ok {
			return
		}
		a.method, a.path = verb(sql), sql
	case core.ProtoMySQL:
		if len(p.data) > 6 && p.data[4] == 22 && p.data[5] == 3 || p.data[0] == 22 && len(p.data) > 2 && p.data[1] == 3 && p.data[2] <= 4 && len(p.data) > 5 && p.data[5] == 1 {
			f.mute = true
			return
		}
		if f.names == nil {
			f.names = map[string]string{}
		}
		sql, prepare, ok := mysqlCall(p.data, f.names)
		if !ok {
			return
		}
		if f.ready = ""; prepare {
			f.ready = sql
			return
		}
		a.method, a.path = verb(sql), sql
	case core.ProtoRedis:
		name := redisCall(p.data)
		if name == "" || name == "AUTH" || name == "HELLO" {
			return
		}
		a.method, a.path = name, name
	}
	w.finish(f)
	f.now = &call{space: w.space, client: key.client.Addr(), server: key.server, out: f.out, proto: f.proto, asked: a, start: p.at, last: p.at}
	f.sized = false
	w.to.open(f.now)
}

func (w *watcher) answer(key flowKey, f *flow, p packet) {
	if f.proto == core.ProtoOther && isMySQLHello(p.data) {
		f.proto = core.ProtoMySQL
		return
	}
	if f.proto == core.ProtoMySQL && f.ready != "" {
		if id := mysqlPrepared(p.data); id != "" && len(f.names) < 500 {
			f.names[id] = f.ready
		}
		f.ready = ""
		return
	}
	c := f.now
	if c == nil || c.done {
		return
	}
	begins := c.first.IsZero()
	if begins {
		switch f.proto {
		case core.ProtoHTTP:
			r, ok := readResponse(p.data)
			if !ok || (r.code < 200 && r.code != 101) {
				return
			}
			c.code, c.failed = r.code, r.code >= 500
			if c.asked.method == "HEAD" {
				r.body = 0
			}
			if r.head > 0 && r.body >= 0 {
				f.sized, f.ends = true, p.seq+uint32(r.head+r.body)
			}
			if r.endless {
				c.first, c.last = p.at, p.at
				w.finish(f)
				return
			}
		case core.ProtoPostgres:
			c.failed = postgresFailed(p.data)
		case core.ProtoMySQL:
			c.failed = mysqlFailed(p.data)
		case core.ProtoRedis:
			c.failed = p.data[0] == '-'
		}
		c.first = p.at
	}
	c.last = p.at
	if f.sized && int32(p.seq+uint32(p.size)-f.ends) >= 0 {
		w.finish(f)
	}
}

// finish clôt la requête en cours d'une connexion.
func (w *watcher) finish(f *flow) {
	if f.now != nil && !f.now.done {
		f.now.done = true
		w.to.close(f.now)
	}
	f.now = nil
}

func (w *watcher) drop(key flowKey, f *flow, at time.Time) {
	if f.now != nil && f.now.first.IsZero() {
		// Coupée sans réponse : le visiteur est parti, ou le service est tombé.
		f.now.failed, f.now.last = true, at
	}
	w.finish(f)
	delete(w.flows, key)
}

// flush rend les octets comptés, et oublie ce qui est fini.
func (w *watcher) flush(now time.Time) map[tallyKey]*tally {
	for key, f := range w.flows {
		if c := f.now; c != nil && !c.first.IsZero() && now.Sub(c.last) > bodyIdle {
			w.finish(f)
		}
		if now.Sub(f.seen) > flowIdle {
			w.drop(key, f, now)
		}
	}
	out := w.count
	w.count = map[tallyKey]*tally{}
	return out
}
