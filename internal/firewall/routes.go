package firewall

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// uplinks nomme les interfaces qui mènent à Internet : celles d'une route par
// défaut. Les réseaux de Docker et un VPN n'en font pas partie.
func uplinks(v4, v6 string) []string {
	out := []string{}
	add := func(name string) {
		if name != "lo" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for line := range strings.Lines(v4) {
		// Interface, destination, passerelle, drapeaux, ..., masque en 8e.
		if f := strings.Fields(line); len(f) >= 8 && f[1] == "00000000" && f[7] == "00000000" {
			add(f[0])
		}
	}
	for line := range strings.Lines(v6) {
		// Destination, longueur, ..., interface en 10e.
		if f := strings.Fields(line); len(f) >= 10 && f[1] == "00" && strings.Trim(f[0], "0") == "" && strings.Trim(f[4], "0") != "" {
			add(f[9])
		}
	}
	slices.Sort(out)
	return out
}

func hostUplinks() []string {
	v4, _ := os.ReadFile("/proc/net/route")
	v6, _ := os.ReadFile("/proc/net/ipv6_route")
	return uplinks(string(v4), string(v6))
}

func addresses(names []string) []netip.Addr {
	var out []netip.Addr
	for _, name := range names {
		i, err := net.InterfaceByName(name)
		if err != nil {
			continue
		}
		list, _ := i.Addrs()
		for _, a := range list {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p.Addr().Unmap())
			}
		}
	}
	return out
}
