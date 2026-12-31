package npm

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestSplitText(t *testing.T) {
	mine := "client_max_body_size 50m;"
	o := core.SplitOrder{Host: "boutique_web-suivante", Port: 8080, Share: 5}
	text := withSplit(mine, o)
	if a := asideOf(text); a == nil || a.Host != o.Host || a.Port != 8080 || a.Share != 5 {
		t.Fatalf("partage illisible : %+v\n%s", a, text)
	}
	o.Share = 50
	if text = withSplit(text, o); strings.Count(text, splitTop) != 1 || asideOf(text).Share != 50 {
		t.Error("un seul partage à la fois :", text)
	}
	if got := withSplit(text, core.SplitOrder{}); got != mine {
		t.Errorf("les réglages d'avant ne sont pas rendus : %q", got)
	}
	if got := withSplit(withSplit("", o), core.SplitOrder{}); got != "" {
		t.Errorf("%q", got)
	}
	r := parseFile("server {\n  set $server \"boutique_web\";\n  set $port 80;\n  server_name a.fr;\n" + text + "\n include conf.d/include/proxy.conf;\n}")
	if len(r) != 2 || r[1].Host != o.Host || r[1].Port != 8080 {
		t.Errorf("la carte ne voit pas la nouvelle version : %+v", r)
	}
}

func TestSplitShares(t *testing.T) {
	for _, share := range []int{5, 10, 25, 50, 100} {
		c, a := regexp.MustCompile(connections(share)), regexp.MustCompile(addresses(share))
		n, four, six := 0, 0, 0
		for i := range 25600 {
			if c.MatchString(fmt.Sprint(i)) {
				n++
			}
			if a.MatchString(fmt.Sprintf("203.0.%d.%d", i/256, i%256)) {
				four++
			}
			if a.MatchString(fmt.Sprintf("2001:db8::%x", 0x1000+i)) {
				six++
			}
		}
		for name, got := range map[string]int{"connexions": n, "IPv4": four, "IPv6": six} {
			if p := float64(got) / 256; p < float64(share)-.5 || p > float64(share)+.5 {
				t.Errorf("%s : %.1f %% pour %d %%", name, p, share)
			}
		}
		if a.MatchString("relais") {
			t.Error("un relais n'est pas une adresse")
		}
	}
	in := regexp.MustCompile(inner)
	for ip, want := range map[string]bool{"10.0.0.2": true, "172.18.0.1": true, "172.32.0.1": false, "203.0.113.9": false, "fd00::1": true, "2a01::1": false, "::1": true, "100.64.0.1": true, "100.128.0.1": false} {
		if in.MatchString(ip) != want {
			t.Error(ip)
		}
	}
}
