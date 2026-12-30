package k3s

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestRanges(t *testing.T) {
	if pods, virtual, ok := ranges(nil); !ok || pods != "10.42.0.0/16" || virtual != "10.43.0.0/16" {
		t.Fatal(pods, virtual, ok)
	}
	used := []netip.Prefix{netip.MustParsePrefix("10.43.7.0/24")}
	if pods, virtual, ok := ranges(used); !ok || pods != "10.52.0.0/16" || virtual != "10.53.0.0/16" {
		t.Fatal("un réseau de Docker est recouvert :", pods, virtual, ok)
	}
	if _, _, ok := ranges([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); ok {
		t.Fatal("aucune plage n'était libre")
	}
}

func TestStep(t *testing.T) {
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"v1.36.8+k3s1", "v1.37.4+k3s1", true}, {"v1.37.1+k3s1", "v1.37.4+k3s1", true},
		{"v1.35.1+k3s1", "v1.37.4+k3s1", false}, {"v1.38.0+k3s1", "v1.37.4+k3s1", false},
		{"v1.37.4+k3s1", "v1.37.4+k3s1", false}, {"", "v1.37.4+k3s1", false},
	} {
		if err := step(c.from, c.to); (err == nil) != c.ok {
			t.Errorf("%s vers %s : %v", c.from, c.to, err)
		}
	}
}

func TestPublicPorts(t *testing.T) {
	text := []byte(config(core.KubeSite{Pods: "10.42.0.0/16", Virtual: "10.43.0.0/16"}))
	if !strings.HasPrefix(string(text), mark) {
		t.Fatal("la configuration n'est plus reconnue comme celle de Nexora")
	}
	off := func(b []byte) []string { _, list, err := settings(b); must(t, err); slices.Sort(list); return list }
	if got := off(text); !slices.Equal(got, []string{"servicelb", "traefik"}) {
		t.Fatal("80 et 443 doivent être libres après l'installation :", got)
	}
	only, err := withPorts(text, core.KubePorts{Balancer: true})
	must(t, err)
	if got := off(only); !slices.Equal(got, []string{"traefik"}) || !strings.HasPrefix(string(only), mark) || !strings.Contains(string(only), "10.42.0.0/16") {
		t.Fatalf("%v\n%s", got, only)
	}
	both, err := withPorts(only, core.KubePorts{Balancer: true, Traefik: true})
	must(t, err)
	if got := off(both); len(got) != 0 {
		t.Fatal(got)
	}
	kept, err := withPorts([]byte("disable: metrics-server\n"), core.KubePorts{Balancer: true, Traefik: true})
	must(t, err)
	if got := off(kept); !slices.Equal(got, []string{"metrics-server"}) {
		t.Fatal("un réglage ajouté à la main est perdu :", got)
	}
}

// Un réglage que K3s refuse ne reste pas.
func TestOpenRevert(t *testing.T) {
	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, filepath.Dir(configFile)), 0o755))
	before := config(core.KubeSite{Pods: "10.42.0.0/16", Virtual: "10.43.0.0/16"})
	must(t, os.WriteFile(filepath.Join(root, configFile), []byte(before), 0o600))
	starts := 0
	h := &host{root: root, run: func(_ context.Context, _ io.Reader, args ...string) ([]byte, error) {
		if args[0] == "systemctl" {
			if starts++; starts == 1 {
				return nil, os.ErrInvalid
			}
		}
		return []byte("True"), nil
	}}
	if err := h.open(t.Context(), core.KubePorts{Balancer: true}, core.KubePorts{}); err == nil {
		t.Fatal("l'échec est passé sous silence")
	}
	after, err := os.ReadFile(filepath.Join(root, configFile))
	must(t, err)
	if string(after) != before || starts != 2 {
		t.Fatalf("%d redémarrages\n%s", starts, after)
	}
}

func TestParseAccess(t *testing.T) {
	at, ca, err := parseAccess([]byte("clusters: [{cluster: {server: 'https://127.0.0.1:6443', certificate-authority-data: b2s=}}]"))
	if err != nil || at != "127.0.0.1:6443" || string(ca) != "ok" {
		t.Fatal(at, ca, err)
	}
}

func TestMemory(t *testing.T) {
	if total, free := memory("MemTotal: 2048 kB\nMemFree: 1 kB\nMemAvailable: 1024 kB\n"); total != 2<<20 || free != 1<<20 {
		t.Fatal(total, free)
	}
}

func TestStill(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	must(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	before := answering(t.Context(), []int{port, 1})
	if !slices.Equal(before, []int{port}) {
		t.Fatal(before)
	}
	must(t, still(t.Context(), before))
	l.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if still(ctx, before) == nil {
		t.Fatal("un port coupé doit défaire l'installation")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
