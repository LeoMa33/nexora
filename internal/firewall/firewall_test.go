package firewall

import (
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

func tcp(ports ...int) []core.PortRef {
	out := []core.PortRef{}
	for _, p := range ports {
		out = append(out, core.PortRef{Port: p, Protocol: "tcp"})
	}
	return out
}

// bench est un serveur imaginaire : SSH y écoute sur 22 et 2200.
func bench(t *testing.T) (k *keeper, kernel *[]core.PortRef, clock *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rules := []core.PortRef{}
	kernel, clock = &rules, &now
	k = &keeper{
		dir: t.TempDir(), now: func() time.Time { return *clock }, uplinks: func() []string { return []string{"eth0"} },
		ssh:    func(p core.PortRef) bool { return p.Port == 22 || p.Port == 2200 },
		load:   func(_ []string, c []core.PortRef) error { *kernel = slices.Clone(c); return nil },
		loaded: func() (int, error) { return len(*kernel), nil },
	}
	return k, kernel, clock
}

func TestConfirmed(t *testing.T) {
	k, kernel, clock := bench(t)
	if err := k.set(tcp(9000)); err != nil {
		t.Fatal(err)
	}
	if err := k.keep(); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Hour)
	*kernel = nil // un redémarrage vide le noyau
	if err := k.tick(); err != nil || !slices.Equal(*kernel, tcp(9000)) {
		t.Errorf("règles : %v (%v)", *kernel, err)
	}
}

func TestUnconfirmedGoesBack(t *testing.T) {
	k, kernel, clock := bench(t)
	_ = k.set(tcp(9000))
	_ = k.keep()
	// Deux changements de suite sans confirmation : revenir au dernier confirmé.
	_ = k.set(tcp(9000, 80))
	_ = k.set(tcp(9000, 80, 443))
	if err := k.tick(); err != nil || len(*kernel) != 3 {
		t.Fatalf("annulé trop tôt : %v (%v)", *kernel, err)
	}
	*clock = clock.Add(trial + time.Second)
	if err := k.tick(); err != nil || !slices.Equal(*kernel, tcp(9000)) {
		t.Errorf("règles : %v (%v)", *kernel, err)
	}
	if err := k.keep(); err == nil {
		t.Error("une confirmation tardive est acceptée")
	}
}

func TestNeverSSH(t *testing.T) {
	k, kernel, _ := bench(t)
	for _, p := range []int{22, 2200} {
		if err := k.set(tcp(9000, p)); err == nil {
			t.Errorf("le port %d a été fermé", p)
		}
	}
	// SSH déménage sur un port déjà fermé : la règle disparaît.
	_ = k.set(tcp(9000, 9022))
	k.ssh = func(p core.PortRef) bool { return p.Port == 9022 }
	if err := k.tick(); err != nil || !slices.Equal(*kernel, tcp(9000)) {
		t.Errorf("règles : %v (%v)", *kernel, err)
	}
}

func TestLeadsToSSH(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-essai\r\n"))
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	all := []listener{{netip.MustParseAddr("127.0.0.1"), port, "tcp", "1"}}
	ref := core.PortRef{Port: port, Protocol: "tcp"}
	if !leadsToSSH(ref, all, map[string]string{"1": "systemd"}) {
		t.Error("SSH lancé par systemd n'est pas reconnu")
	}
	// Un serveur Git dans un conteneur parle aussi SSH, mais se ferme.
	if leadsToSSH(ref, all, map[string]string{"1": "docker-proxy"}) {
		t.Error("un conteneur est pris pour le SSH du serveur")
	}
	if !leadsToSSH(core.PortRef{Port: 22, Protocol: "tcp"}, nil, nil) {
		t.Error("le port 22 se ferme")
	}
}

func TestParse(t *testing.T) {
	const text = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 111 1
   1: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 222 1
   2: 0A00000A:0016 0500000A:D431 01 00000000:00000000 00:00000000 00000000     0        0 333 1
   3: 010011AC:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 444 1
`
	all := parseSockets(text, "tcp")
	if len(all) != 3 || all[1].addr.String() != "127.0.0.1" || all[1].port != 3000 || all[2].addr.String() != "172.17.0.1" {
		t.Fatalf("prises : %+v", all)
	}
	if out := outside(all, []netip.Addr{netip.MustParseAddr("203.0.113.5")}); len(out) != 1 || out[0].port != 8080 {
		t.Errorf("visibles : %+v", out)
	}
	six := parseSockets("0: 00000000000000000000000001000000:0016 0:0 0A 0 0 0 0 0 0 9", "tcp")
	if len(six) == 1 && six[0].addr.String() != "::1" {
		t.Errorf("IPv6 : %+v", six)
	}
	v4 := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\nens3\t00000000\t0100000A\t0003\t0\t0\t0\t00000000\ndocker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\n"
	v6 := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 ens3\n" +
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo\n"
	if got := uplinks(v4, v6); !slices.Equal(got, []string{"ens3"}) {
		t.Errorf("interfaces : %v", got)
	}
}
