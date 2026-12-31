package probe

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/bpf"

	"github.com/LeoMa33/nexora/internal/core"
)

func ip4(src, dst string, flags byte, seq uint32, data string) []byte {
	a, b := netip.MustParseAddrPort(src), netip.MustParseAddrPort(dst)
	p := make([]byte, 40+len(data))
	p[0], p[9] = 0x45, 6
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	x, y := a.Addr().As4(), b.Addr().As4()
	copy(p[12:], x[:])
	copy(p[16:], y[:])
	binary.BigEndian.PutUint16(p[20:], a.Port())
	binary.BigEndian.PutUint16(p[22:], b.Port())
	binary.BigEndian.PutUint32(p[24:], seq)
	p[32], p[33] = 5<<4, flags
	copy(p[40:], data)
	return p
}

func TestFilterKeepsWhatMatters(t *testing.T) {
	code, err := filter()
	if err != nil {
		t.Fatal(err)
	}
	list, _ := bpf.Disassemble(code)
	vm, err := bpf.NewVM(list)
	if err != nil {
		t.Fatal(err)
	}
	udp := ip4("10.0.0.1:1", "10.0.0.2:2", flagSYN, 0, "abc")
	udp[9] = 17
	for name, c := range map[string]struct {
		b    []byte
		keep bool
	}{
		"ouverture":               {ip4("10.0.0.1:1", "10.0.0.2:2", flagSYN, 0, ""), true},
		"fermeture":               {ip4("10.0.0.1:1", "10.0.0.2:2", flagFIN|flagACK, 0, ""), true},
		"données":                 {ip4("10.0.0.1:1", "10.0.0.2:2", flagACK, 0, "x"), true},
		"simple accusé":           {ip4("10.0.0.1:1", "10.0.0.2:2", flagACK, 0, ""), false},
		"autre protocole que TCP": {udp, false},
	} {
		n, err := vm.Run(c.b)
		if err != nil || (n > 0) != c.keep {
			t.Errorf("%s : %d octets gardés, erreur %v", name, n, err)
		}
	}
}

func TestVeilHidesValues(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT * FROM users WHERE mail = 'lea@exemple.fr' AND id=42": "SELECT * FROM users WHERE mail = ? AND id=?",
		"SELECT 'l''été', E'a\\'b' -- secret 12\n, $1":                "SELECT ?, E? , $1",
		"insert into t2 values (1, 'x', 3.5)":                         "insert into t2 values (?, …)",
		"SELECT /* jeton abc */ $$corps secret$$":                     "SELECT ?",
		"SELECT * FROM t WHERE a = 'texte coupé en rout":              "SELECT * FROM t WHERE a = ?",
	} {
		if got := veil(in, "'"); got != want {
			t.Errorf("%q devient %q, attendu %q", in, got, want)
		}
	}
	if got := veil(`SELECT "secret"`, `'"`); got != "SELECT ?" {
		t.Errorf("texte MySQL visible : %q", got)
	}
}

func TestTidyPathHidesTokens(t *testing.T) {
	for in, want := range map[string]string{
		"/login?token=abc": "/login",
		"/reset/9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c/suite":  "/reset/…/suite",
		"/assets/application-principale-3f2a91bc.min.js": "/assets/application-principale-3f2a91bc.min.js",
		"http://exemple.fr/a#b":                          "/a",
		"/api/articles/12":                               "/api/articles/12",
	} {
		if got := tidyPath(in); got != want {
			t.Errorf("%q devient %q, attendu %q", in, got, want)
		}
	}
}

func TestRefOf(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for in, want := range map[string]string{
		"0::/system.slice/docker-" + id + ".scope": "docker:" + id,
		"0::/kubepods.slice/kubepods-besteffort-pod5f27c558_359d_4032_8e42_9979b27ef907.slice/cri-containerd-" + id + ".scope": "pod:5f27c558-359d-4032-8e42-9979b27ef907",
		"0::/user.slice": "",
	} {
		if got := refOf(in); got != want {
			t.Errorf("%q donne %q, attendu %q", in, got, want)
		}
	}
}

const (
	visitor = "203.0.113.9:50000"
	proxyIn = "10.0.1.2:80"
	proxy   = "10.0.1.2:40000"
	web     = "10.0.1.3:8080"
	webOut  = "10.0.1.3:41000"
	base    = "10.0.1.4:5432"
)

type bench struct {
	t     *testing.T
	j     *joiner
	w     map[uint64]*watcher
	start time.Time
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, j: newJoiner(), w: map[uint64]*watcher{}, start: time.Now().Add(-time.Minute)}
	b.j.know(map[uint64]space{
		1: {ref: "npm", addrs: []netip.Addr{netip.MustParseAddr("10.0.1.2")}},
		2: {ref: "web", addrs: []netip.Addr{netip.MustParseAddr("10.0.1.3")}},
		3: {ref: "base", addrs: []netip.Addr{netip.MustParseAddr("10.0.1.4")}},
	}, nil)
	for i := range uint64(4) {
		b.w[i] = newWatcher(i, b.j)
	}
	return b
}

// pass fait voir un paquet à un conteneur, à un instant donné.
func (b *bench) pass(space uint64, out bool, ms int, src, dst string, flags byte, seq uint32, data string) {
	p, ok := parse(ip4(src, dst, flags, seq, data))
	if !ok {
		b.t.Fatal("paquet illisible")
	}
	p.out, p.at = out, b.start.Add(time.Duration(ms)*time.Millisecond)
	b.w[space].take(p)
}

func (b *bench) report() ([]core.Flow, []core.Request) {
	var counts []map[tallyKey]*tally
	now := b.start.Add(10 * time.Second)
	for i := range uint64(4) {
		counts = append(counts, b.w[i].flush(now))
	}
	flows, list, _ := b.j.report(now, counts)
	return flows, list
}

func msg(kind byte, body string) string {
	return string(kind) + string(binary.BigEndian.AppendUint32(nil, uint32(len(body)+4))) + body
}

func TestFollowsARequestToTheDatabase(t *testing.T) {
	b := newBench(t)
	b.pass(1, false, 0, visitor, proxyIn, flagSYN, 1, "")
	b.pass(1, false, 1, visitor, proxyIn, flagACK, 2, "GET /panier?id=3 HTTP/1.1\r\nHost: Boutique.exemple.fr\r\n\r\n")
	b.pass(2, false, 3, proxy, web, flagACK, 1, "GET /panier?id=3 HTTP/1.1\r\nHost: boutique.exemple.fr\r\nX-Forwarded-For: 203.0.113.9\r\n\r\n")
	b.pass(3, false, 5, webOut, base, flagACK, 1, msg('Q', "SELECT * FROM paniers WHERE id = 3\x00"))
	b.pass(3, true, 9, base, webOut, flagACK, 1, msg('T', "colonne")+msg('Z', "I"))
	b.pass(2, true, 20, web, proxy, flagACK, 1, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nsal")
	b.pass(2, true, 30, web, proxy, flagACK, 42, "ut")
	b.pass(1, true, 32, proxyIn, visitor, flagACK, 1, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	flows, list := b.report()
	if len(list) != 3 {
		t.Fatalf("3 requêtes attendues : %+v", list)
	}
	by := map[string]core.Request{}
	for _, r := range list {
		by[r.To] = r
	}
	if by["npm"].Parent != "" || by["web"].Parent != by["npm"].ID || by["base"].Parent != by["web"].ID {
		t.Errorf("parcours faux : %+v", list)
	}
	if r := by["web"]; r.Path != "/panier" || r.Host != "boutique.exemple.fr" || r.Code != 200 || r.Took != 27 || !r.Public || r.From != "npm" {
		t.Errorf("requête web fausse : %+v", r)
	}
	if r := by["base"]; r.Path != "SELECT * FROM paniers WHERE id = ?" || r.Method != "SELECT" || r.Failed {
		t.Errorf("requête SQL fausse : %+v", r)
	}
	seen := map[string]core.Flow{}
	for _, f := range flows {
		seen[f.From+">"+f.To] = f
	}
	if f := seen["npm>web"]; f.Requests != 1 || f.Public != 1 || f.Port != 8080 || f.Received == 0 {
		t.Errorf("lien faux : %+v", f)
	}
	if f := seen[">npm"]; f.Opened != 1 || f.Requests != 1 {
		t.Errorf("entrée fausse : %+v", f)
	}
}

// Derrière un relais ou le réseau de Kubernetes, l'adresse de l'appelant est
// remplacée : la même requête, partie juste avant, dit qui appelle.
func TestFindsTheCallerBehindARelay(t *testing.T) {
	b := newBench(t)
	b.j.spaces[0] = space{ref: "relais", relay: true, addrs: []netip.Addr{netip.MustParseAddr("172.17.0.1")}}
	ask := "GET /etat HTTP/1.1\r\nHost: interne\r\n\r\n"
	b.pass(1, true, 0, proxy, "172.17.0.1:23000", flagACK, 1, ask)
	b.pass(0, true, 1, "172.17.0.1:55555", web, flagACK, 1, ask)
	b.pass(2, false, 2, "172.17.0.1:55555", web, flagACK, 1, ask)
	b.pass(2, true, 4, web, "172.17.0.1:55555", flagACK, 1, "HTTP/1.1 503 Non\r\nContent-Length: 0\r\n\r\n")
	b.pass(1, true, 5, proxy, "172.17.0.1:23000", flagFIN|flagACK, 60, "")
	flows, list := b.report()
	if len(list) != 1 || list[0].From != "npm" || list[0].To != "web" || !list[0].Failed {
		t.Fatalf("appelant non retrouvé : %+v", list)
	}
	for _, f := range flows {
		if f.To == "web" && (f.From != "npm" || f.Errors != 1) {
			t.Errorf("octets mal attribués : %+v", f)
		}
	}
}

func TestIgnoresHealthChecks(t *testing.T) {
	b := newBench(t)
	b.pass(2, false, 0, "10.42.0.1:5000", web, flagACK, 1, "GET /ready HTTP/1.1\r\nHost: x\r\nUser-Agent: kube-probe/1.35\r\n\r\n")
	b.pass(2, true, 1, web, "10.42.0.1:5000", flagACK, 1, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	if flows, list := b.report(); len(list) != 0 || (len(flows) > 0 && flows[0].Requests != 0) {
		t.Errorf("contrôle compté : %+v %+v", flows, list)
	}
}

func TestPreparedStatements(t *testing.T) {
	names := map[string]string{}
	sql, call := postgresCall([]byte(msg('P', "s1\x00SELECT nom FROM t WHERE id=$1\x00\x00\x00")+msg('S', "")), names)
	if !call || sql != "SELECT nom FROM t WHERE id=$1" {
		t.Fatal(sql)
	}
	if sql, call = postgresCall([]byte(msg('B', "\x00s1\x00secret")+msg('E', "\x00\x00\x00\x00\x00")), names); !call || sql != "SELECT nom FROM t WHERE id=$1" {
		t.Error("requête préparée oubliée :", sql)
	}
	if !postgresFailed([]byte(msg('2', "") + msg('E', "SERREUR"))) {
		t.Error("erreur manquée")
	}
	if redisCall([]byte("*3\r\n$3\r\nset\r\n$3\r\ncle\r\n$6\r\nsecret\r\n")) != "SET" {
		t.Error("commande Redis non reconnue")
	}
}

func TestSamplingKeepsErrors(t *testing.T) {
	b := newBench(t)
	b.start = b.start.Add(0)
	var list []*call
	for i := range uint64(3000) {
		list = append(list, &call{id: i + 1, space: 2, proto: core.ProtoHTTP, failed: i%100 == 0})
	}
	out, share := b.j.sample(list)
	bad := 0
	for _, r := range out {
		if r.Failed {
			bad++
		}
	}
	if share != .1 || bad != 30 || len(out) < 150 || len(out) > 600 {
		t.Errorf("part %v, %d gardées dont %d échecs", share, len(out), bad)
	}
}
