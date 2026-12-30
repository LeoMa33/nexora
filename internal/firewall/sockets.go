package firewall

import (
	"cmp"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// listener est une prise réseau du serveur qui attend des connexions.
type listener struct {
	addr     netip.Addr
	port     int
	protocol string
	inode    string
}

// parseSockets lit /proc/net/{tcp,udp}{,6}. TCP écoute dans l'état 0A, UDP sans
// correspondant dans l'état 07.
func parseSockets(text, protocol string) []listener {
	var out []listener
	want := map[string]string{"tcp": "0A", "udp": "07"}[protocol]
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != want {
			continue
		}
		ip, port, ok := strings.Cut(f[1], ":")
		n, err := strconv.ParseUint(port, 16, 16)
		addr, good := parseAddr(ip)
		if !ok || err != nil || !good {
			continue
		}
		out = append(out, listener{addr, int(n), protocol, f[9]})
	}
	return out
}

// parseAddr lit une adresse écrite par le noyau : des mots de 32 bits, chacun
// dans l'ordre de la machine (petit-boutiste sur amd64 et arm64).
func parseAddr(text string) (netip.Addr, bool) {
	b, err := hex.DecodeString(text)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return netip.Addr{}, false
	}
	for i := 0; i < len(b); i += 4 {
		slices.Reverse(b[i : i+4])
	}
	a, ok := netip.AddrFromSlice(b)
	return a.Unmap(), ok
}

// owners donne le nom du programme derrière chaque prise.
func owners() map[string]string {
	out := map[string]string{}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, dir := range dirs {
		name := ""
		links, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, l := range links {
			to, err := os.Readlink(filepath.Join(dir, "fd", l.Name()))
			inode, ok := strings.CutPrefix(to, "socket:[")
			if err != nil || !ok {
				continue
			}
			if name == "" {
				b, _ := os.ReadFile(filepath.Join(dir, "comm"))
				name = strings.TrimSpace(string(b))
			}
			inode = strings.TrimSuffix(inode, "]")
			// Un même port peut être tenu par systemd et par le programme qu'il a lancé.
			if out[inode] == "" || out[inode] == "systemd" {
				out[inode] = name
			}
		}
	}
	return out
}

func listeners() []listener {
	var out []listener
	for _, f := range []string{"tcp", "tcp6", "udp", "udp6"} {
		b, _ := os.ReadFile("/proc/net/" + f)
		out = append(out, parseSockets(string(b), f[:3])...)
	}
	return out
}

func isDocker(program string) bool { return program == "dockerd" || program == "docker-proxy" }

func isSSHProgram(program string) bool {
	return strings.HasPrefix(program, "sshd") || program == "dropbear"
}

// speaksSSH reconnaît SSH à sa première ligne, quel que soit le programme.
func speaksSSH(l listener) bool {
	addr := l.addr
	if addr.IsUnspecified() {
		addr = netip.MustParseAddr("127.0.0.1")
	}
	c, err := net.DialTimeout("tcp", netip.AddrPortFrom(addr, uint16(l.port)).String(), time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	head := make([]byte, 4)
	n, _ := c.Read(head)
	return string(head[:n]) == "SSH-"
}

// leadsToSSH dit si fermer ce port couperait l'accès au serveur. Dans le
// doute, il répond oui.
func leadsToSSH(port core.PortRef, all []listener, by map[string]string) bool {
	if port.Protocol != "tcp" {
		return false
	}
	if port.Port == 22 {
		return true
	}
	for _, l := range all {
		if l.port != port.Port || l.protocol != "tcp" {
			continue
		}
		if p := by[l.inode]; isSSHProgram(p) || (!isDocker(p) && speaksSSH(l)) {
			return true
		}
	}
	return false
}

// outside retire ce que l'extérieur ne peut pas joindre.
func outside(all []listener, own []netip.Addr) []listener {
	return slices.DeleteFunc(slices.Clone(all), func(l listener) bool {
		// Client DHCP : le serveur l'utilise pour garder son adresse.
		dhcp := l.protocol == "udp" && (l.port == 68 || l.port == 546)
		return dhcp || (!l.addr.IsUnspecified() && !slices.Contains(own, l.addr))
	})
}

func openPorts(own []netip.Addr) []core.OpenPort {
	all, by := listeners(), owners()
	seen := map[core.PortRef]int{}
	out := []core.OpenPort{}
	for _, l := range outside(all, own) {
		ref, program := core.PortRef{Port: l.port, Protocol: l.protocol}, by[l.inode]
		// Les programmes qui interrogent Internet en UDP prennent un port au hasard.
		if l.protocol == "udp" && l.port >= 32768 && !isDocker(program) {
			continue
		}
		if i, ok := seen[ref]; ok {
			out[i].Program = cmp.Or(out[i].Program, program)
			out[i].Docker = out[i].Docker || isDocker(program)
			continue
		}
		seen[ref] = len(out)
		out = append(out, core.OpenPort{PortRef: ref, Program: program, Docker: isDocker(program)})
	}
	for i := range out {
		out[i].SSH = leadsToSSH(out[i].PortRef, all, by)
	}
	slices.SortFunc(out, func(a, b core.OpenPort) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
	})
	return out
}

// Listening liste les ports où quelque chose écoute, même sur une adresse locale.
func Listening() []int {
	out := []int{}
	for _, l := range listeners() {
		out = append(out, l.port)
	}
	return out
}
