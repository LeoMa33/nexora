package firewall

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	exitsFile = "sorties.json"
	// exitTable est à part de celle des ports : régler l'une ne touche pas l'autre.
	exitTable   = "nexora_sorties"
	lookupEvery = 30 * time.Second
	// remember garde une adresse que son nom ne donne plus : un service peut
	// l'avoir apprise juste avant.
	remember = 24 * time.Hour
)

// Exits dit quels services sont privés d'Internet, et où ils tournent.
type Exits struct {
	Cuts []core.Cut `json:"cuts"`
	// Places donne les adresses de leurs conteneurs, par CutKey.
	Places map[string][]string `json:"places"`
	// Seen retient les adresses de chaque nom, avec la dernière fois où il les a données.
	Seen map[string]map[string]int64 `json:"seen"`
	// Asked est l'heure de la dernière recherche de noms.
	Asked int64 `json:"asked"`
}

// ExitOrder change la liste des services ou la place de leurs conteneurs. Ce
// qui est absent ne change pas.
type ExitOrder struct {
	Cuts   []core.Cut          `json:"cuts,omitempty"`
	Clear  bool                `json:"clear,omitempty"` // Cuts vide est voulu
	Places map[string][]string `json:"places,omitempty"`
}

// CutKey désigne un service sans le confondre avec celui d'un autre orchestrateur.
func CutKey(c core.Cut) string {
	if c.Compose {
		return "compose " + c.Name
	}
	return "swarm " + c.Name
}

// warden tient les sorties. Les champs changent pour les tests.
type warden struct {
	dir     string
	now     func() time.Time
	uplinks func() []string
	lookup  func(context.Context, []string) map[string][]string
	load    func([]string, []exit) error
	loaded  func() string
}

func newWarden() *warden {
	return &warden{dir: Dir, now: time.Now, uplinks: hostUplinks, lookup: lookup, load: loadExits, loaded: loadedExits}
}

func (w *warden) serve(in io.Reader) (Exits, error) {
	var o ExitOrder
	if err := json.NewDecoder(in).Decode(&o); err != nil {
		return Exits{}, err
	}
	var was []core.Cut
	s, err := change(w.dir, exitsFile, func(s *Exits) (bool, error) {
		was = s.Cuts
		if o.Cuts != nil || o.Clear {
			s.Cuts = o.Cuts
		}
		if o.Places != nil {
			s.Places = o.Places
		}
		return o.Cuts != nil || o.Clear || o.Places != nil, nil
	})
	if err != nil {
		return s, err
	}
	fresh := slices.ContainsFunc(hostsOf(s), func(h string) bool { return len(s.Seen[h]) == 0 })
	s, err = w.apply(context.Background(), s, fresh)
	if err != nil && (o.Cuts != nil || o.Clear) {
		// Un refus ne doit pas s'appliquer plus tard, à la prochaine vérification.
		_, _ = change(w.dir, exitsFile, func(s *Exits) (bool, error) { s.Cuts = was; return true, nil })
	}
	return s, err
}

func (w *warden) tick(ctx context.Context) error {
	s, err := change(w.dir, exitsFile, func(*Exits) (bool, error) { return false, nil })
	if err != nil {
		return err
	}
	_, err = w.apply(ctx, s, w.now().Sub(time.Unix(s.Asked, 0)) > lookupEvery)
	return err
}

func (w *warden) apply(ctx context.Context, s Exits, ask bool) (Exits, error) {
	if hosts := hostsOf(s); ask && len(hosts) > 0 {
		// Chercher un nom peut être long : le fichier n'est pas retenu pendant ce temps.
		found := w.lookup(ctx, hosts)
		var err error
		s, err = change(w.dir, exitsFile, func(s *Exits) (bool, error) { s.learn(found, w.now()); return true, nil })
		if err != nil {
			return s, err
		}
	}
	ups, rules := w.uplinks(), s.rules()
	if len(rules) > 0 && len(ups) == 0 {
		return s, core.Refusal("Aucune interface vers Internet n'a été trouvée sur ce serveur.")
	}
	if want := mark(ups, rules); want != w.loaded() {
		return s, w.load(ups, rules)
	}
	return s, nil
}

func (s *Exits) learn(found map[string][]string, now time.Time) {
	s.Asked = now.Unix()
	next := map[string]map[string]int64{}
	for _, h := range hostsOf(*s) {
		next[h] = map[string]int64{}
		for ip, at := range s.Seen[h] {
			if now.Sub(time.Unix(at, 0)) < remember {
				next[h][ip] = at
			}
		}
		for _, ip := range found[h] {
			next[h][ip] = now.Unix()
		}
	}
	s.Seen = next
}

// hostsOf liste les noms à chercher.
func hostsOf(s Exits) []string {
	out := []string{}
	for _, c := range s.Cuts {
		for _, a := range c.Allow {
			if _, err := netip.ParseAddr(a.Host); err != nil {
				out = append(out, a.Host)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// lookup demande l'adresse de chaque nom. Un nom sans réponse est absent.
func lookup(ctx context.Context, hosts []string) map[string][]string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = map[string][]string{}
	)
	slots := make(chan struct{}, 16)
	for _, h := range hosts {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			list, err := net.DefaultResolver.LookupNetIP(ctx, "ip", h+".")
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, a := range list {
				out[h] = append(out[h], a.Unmap().String())
			}
		})
	}
	wg.Wait()
	return out
}

// exit est une règle : ce qui part de From vers To, ou vers tout si To est
// vide, passe ou est refusé. Les adresses d'une liste sont d'une même famille.
type exit struct {
	From, To []netip.Addr
	Port     int
	Pass     bool
}

// rules écrit les règles dans l'ordre où le noyau les lit : pour chaque
// service, ce qui reste permis, puis le refus de tout le reste.
func (s Exits) rules() []exit {
	out := []exit{}
	for _, c := range s.Cuts {
		for _, from := range families(s.Places[CutKey(c)]) {
			if len(from) == 0 {
				continue
			}
			if len(c.Allow) > 0 {
				// Sans annuaire de noms, une adresse permise resterait introuvable.
				out = append(out, exit{From: from, Port: 53, Pass: true})
			}
			byPort := map[int][]string{}
			for _, a := range c.Allow {
				if _, err := netip.ParseAddr(a.Host); err == nil {
					byPort[a.Port] = append(byPort[a.Port], a.Host)
				}
				byPort[a.Port] = append(byPort[a.Port], slices.Collect(maps.Keys(s.Seen[a.Host]))...)
			}
			for _, port := range slices.Sorted(maps.Keys(byPort)) {
				if to := families(byPort[port])[family(from[0])]; len(to) > 0 {
					out = append(out, exit{from, to, port, true})
				}
			}
			out = append(out, exit{From: from})
		}
	}
	return out
}

func family(a netip.Addr) int {
	if a.Is4() {
		return 0
	}
	return 1
}

// families range des adresses : IPv4, puis IPv6.
func families(list []string) [2][]netip.Addr {
	out := [2][]netip.Addr{}
	for _, text := range list {
		if a, err := netip.ParseAddr(text); err == nil {
			a = a.Unmap()
			out[family(a)] = append(out[family(a)], a)
		}
	}
	for i := range out {
		slices.SortFunc(out[i], netip.Addr.Compare)
		out[i] = slices.Compact(out[i])
	}
	return out
}

// mark nomme un jeu de règles d'après son contenu : le retrouver dans le noyau
// suffit à savoir qu'il est en place.
func mark(ups []string, rules []exit) string {
	if len(rules) == 0 {
		return ""
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "2 %v %v", ups, rules)
	return "s" + strconv.FormatUint(h.Sum64(), 36)
}

// near sont les adresses qui ne sont pas Internet. 169.254.0.0/16 n'y est pas :
// un hébergeur y donne parfois les clés du serveur.
var near = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"),
}

func loadExits(ups []string, rules []exit) error {
	// Le noyau répond à chaque règle : ses réponses doivent tenir dans la file.
	c, err := nftables.New(nftables.WithSockOptions(func(n *netlink.Conn) error { return n.SetReadBuffer(8 << 20) }))
	if err != nil {
		return err
	}
	table := c.AddTable(&nftables.Table{Family: nftables.TableFamilyINet, Name: exitTable})
	c.DelTable(table)
	if len(rules) > 0 {
		c.AddTable(table)
		// Ce qui sort d'un conteneur traverse le serveur : ces règles ne voient
		// jamais ce que le serveur envoie lui-même.
		accept := nftables.ChainPolicyAccept
		entry := c.AddChain(&nftables.Chain{Name: "depart", Table: table, Type: nftables.ChainTypeFilter,
			Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityFilter, Policy: &accept})
		list := c.AddChain(&nftables.Chain{Name: mark(ups, rules), Table: table})
		// Une réponse à un visiteur va dans l'autre sens que sa connexion.
		c.AddRule(&nftables.Rule{Table: table, Chain: entry, Exprs: []expr.Any{
			&expr.Ct{Key: expr.CtKeyDIRECTION, Register: 1}, same([]byte{1}), &expr.Verdict{Kind: expr.VerdictAccept}}})
		for _, name := range ups {
			b := make([]byte, unix.IFNAMSIZ)
			copy(b, name)
			c.AddRule(&nftables.Rule{Table: table, Chain: entry, Exprs: []expr.Any{
				&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1}, same(b), &expr.Verdict{Kind: expr.VerdictJump, Chain: list.Name}}})
		}
		for _, p := range near {
			c.AddRule(&nftables.Rule{Table: table, Chain: list, Exprs: append(toNet(p), &expr.Verdict{Kind: expr.VerdictReturn})})
		}
		for _, x := range rules {
			lines, err := x.exprs(func(list []netip.Addr) (*nftables.Set, error) {
				kind := nftables.TypeIPAddr
				if list[0].Is6() {
					kind = nftables.TypeIP6Addr
				}
				items := []nftables.SetElement{}
				for _, a := range list {
					items = append(items, nftables.SetElement{Key: a.AsSlice()})
				}
				set := &nftables.Set{Table: table, Anonymous: true, Constant: true, KeyType: kind}
				return set, c.AddSet(set, items)
			})
			if err != nil {
				return err
			}
			for _, e := range lines {
				c.AddRule(&nftables.Rule{Table: table, Chain: list, Exprs: e})
			}
		}
	}
	if err := c.Flush(); err != nil {
		return fmt.Errorf("appliquer les sorties : %w", err)
	}
	return nil
}

func same(data []byte) *expr.Cmp { return &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: data} }

// address charge l'adresse de départ ou d'arrivée d'un paquet.
func address(six, source bool) []expr.Any {
	family, size, at := byte(unix.NFPROTO_IPV4), uint32(4), uint32(16)
	if six {
		family, size, at = unix.NFPROTO_IPV6, 16, 24
	}
	if source {
		at -= size
	}
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1}, same([]byte{family}),
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: at, Len: size},
	}
}

func toNet(p netip.Prefix) []expr.Any {
	size := p.Addr().BitLen() / 8
	return append(address(p.Addr().Is6(), false),
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: uint32(size), Mask: net.CIDRMask(p.Bits(), size*8), Xor: make([]byte, size)},
		same(p.Masked().Addr().AsSlice()))
}

func (x exit) exprs(group func([]netip.Addr) (*nftables.Set, error)) ([][]expr.Any, error) {
	// Une liste ne sert qu'à une règle : le noyau la retire avec elle.
	base := func() ([]expr.Any, error) {
		out := []expr.Any{}
		for i, list := range [][]netip.Addr{x.From, x.To} {
			if len(list) == 0 {
				continue
			}
			set, err := group(list)
			if err != nil {
				return nil, err
			}
			out = append(append(out, address(list[0].Is6(), i == 0)...), &expr.Lookup{SourceRegister: 1, SetName: set.Name, SetID: set.ID})
		}
		return out, nil
	}
	if !x.Pass || x.Port == 0 {
		line, err := base()
		if x.Pass {
			return [][]expr.Any{append(line, &expr.Verdict{Kind: expr.VerdictReturn})}, err
		}
		// Refuser tout de suite évite au service d'attendre une réponse qui ne viendra pas.
		return [][]expr.Any{append(line, &expr.Counter{}, &expr.Reject{Type: unix.NFT_REJECT_ICMPX_UNREACH, Code: unix.NFT_REJECT_ICMPX_ADMIN_PROHIBITED})}, err
	}
	out := [][]expr.Any{}
	for _, proto := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
		line, err := base()
		if err != nil {
			return nil, err
		}
		out = append(out, append(line,
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, same([]byte{proto}),
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
			same(binary.BigEndian.AppendUint16(nil, uint16(x.Port))), &expr.Verdict{Kind: expr.VerdictReturn}))
	}
	return out, nil
}

// loadedExits lit la marque des règles en place, vide s'il n'y en a pas.
func loadedExits() string {
	c, err := nftables.New()
	if err != nil {
		return ""
	}
	list, err := c.ListChainsOfTableFamily(nftables.TableFamilyINet)
	if err != nil {
		return ""
	}
	found, entry := "", false
	for _, x := range list {
		if x.Table.Name == exitTable {
			entry = entry || x.Name == "depart"
			if strings.HasPrefix(x.Name, "s") {
				found = x.Name
			}
		}
	}
	if found != "" && !entry {
		return "incomplet"
	}
	return found
}
