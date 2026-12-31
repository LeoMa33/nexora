package firewall

import (
	"context"
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

func order(t *testing.T, w *warden, o ExitOrder) Exits {
	t.Helper()
	raw, _ := json.Marshal(o)
	s, err := w.serve(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestExits(t *testing.T) {
	var (
		clock   = time.Unix(1_700_000_000, 0)
		names   = map[string][]string{"api.exemple.com": {"203.0.113.4", "2001:db8::4"}}
		kernel  []exit
		sum     string
		loads   int
		at      = func(s string) []netip.Addr { return []netip.Addr{netip.MustParseAddr(s)} }
		lookups int
	)
	w := &warden{dir: t.TempDir(), now: func() time.Time { return clock }, uplinks: func() []string { return []string{"eth0"} },
		lookup: func(context.Context, []string) map[string][]string { lookups++; return names },
		load: func(ups []string, r []exit) error {
			kernel, sum, loads = r, mark(ups, r), loads+1
			return nil
		},
		loaded: func() string { return sum }}

	cut := core.Cut{Name: "robot", Allow: []core.Outlet{{Host: "api.exemple.com", Port: 443}}}
	order(t, w, ExitOrder{Cuts: []core.Cut{cut}, Places: map[string][]string{CutKey(cut): {"172.18.0.4"}}})
	want := []exit{{From: at("172.18.0.4"), Port: 53, Pass: true}, {at("172.18.0.4"), at("203.0.113.4"), 443, true}, {From: at("172.18.0.4")}}
	if !reflect.DeepEqual(kernel, want) {
		t.Fatalf("%v, attendu %v", kernel, want)
	}

	// L'ancienne adresse reste permise un jour : le service peut s'en servir encore.
	names = map[string][]string{"api.exemple.com": {"203.0.113.5"}}
	clock = clock.Add(time.Minute)
	if err := w.tick(context.Background()); err != nil || len(kernel) != 3 || len(kernel[1].To) != 2 {
		t.Fatal(err, kernel)
	}
	// Un annuaire muet ne retire rien, et rien n'est rechargé sans raison.
	names, clock = nil, clock.Add(time.Minute)
	was := loads
	if err := w.tick(context.Background()); err != nil || len(kernel[1].To) != 2 || loads != was {
		t.Fatal(err, kernel, loads)
	}
	n := lookups
	if _ = w.tick(context.Background()); lookups != n {
		t.Error("les noms sont cherchés trop souvent")
	}
	// Des règles effacées par un autre programme reviennent.
	sum = ""
	if _ = w.tick(context.Background()); loads != was+1 {
		t.Error("les règles ne sont pas revenues")
	}
	// Le conteneur relancé ailleurs, puis Internet rendu.
	order(t, w, ExitOrder{Places: map[string][]string{CutKey(cut): {"172.18.0.9"}}})
	if kernel[0].From[0] != at("172.18.0.9")[0] {
		t.Fatal(kernel)
	}
	if s := order(t, w, ExitOrder{Clear: true}); len(s.Cuts) != 0 || len(kernel) != 0 {
		t.Fatal(s, kernel)
	}
}
