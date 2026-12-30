package k3s

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/firewall"
)

const (
	gib = int64(1) << 30

	mark       = "# Écrit par Nexora."
	configFile = "/etc/rancher/k3s/config.yaml"
	accessFile = "/etc/rancher/k3s/k3s.yaml"
	binary     = "/usr/local/bin/k3s"
)

// Ports sont ceux que K3s ouvre à tout le monde : Nexora les ferme côté Internet.
var Ports = []core.PortRef{{Port: 6443, Protocol: "tcp"}, {Port: 10250, Protocol: "tcp"}}

// taken réunit tous les ports qu'il faut libres.
var taken = []int{6443, 6444, 10248, 10249, 10250, 10256, 10257, 10258, 10259}

var versionText = regexp.MustCompile(`v\d+\.\d+\.\d+\S*`)

func (h *host) path(p string) string { return filepath.Join(h.root, p) }

func (h *host) has(p string) bool {
	_, err := os.Stat(h.path(p))
	return err == nil
}

// site examine le serveur sans rien y changer.
func (h *host) site(ctx context.Context, used []netip.Prefix) (core.KubeSite, error) {
	s := core.KubeSite{Offer: Version, CPUs: runtime.NumCPU(), Blocks: []string{}, Warnings: []string{}}
	if h.has(binary) || h.has("/etc/systemd/system/k3s.service") || h.has("/etc/systemd/system/k3s-agent.service") {
		out, err := h.run(ctx, nil, binary, "--version")
		if err != nil {
			return s, fmt.Errorf("lire la version de K3s : %w", err)
		}
		s.Installed = string(versionText.Find(out))
		conf, _ := os.ReadFile(h.path(configFile))
		s.Ours = bytes.HasPrefix(conf, []byte(mark))
		if s.Ours {
			if _, off, err := settings(conf); err == nil {
				s.Public = core.KubePorts{Balancer: !slices.Contains(off, "servicelb"), Traefik: !slices.Contains(off, "traefik")}
			}
		}
		return s, nil
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return s, err
	}
	s.Memory, s.Free = memory(string(mem))
	var disk unix.Statfs_t
	if err := unix.Statfs(h.path("/var/lib"), &disk); err != nil {
		return s, err
	}
	s.Disk = int64(disk.Bavail) * int64(disk.Bsize)

	block := func(bad bool, text string) {
		if bad {
			s.Blocks = append(s.Blocks, text)
		}
	}
	warn := func(bad bool, text string) {
		if bad {
			s.Warnings = append(s.Warnings, text)
		}
	}
	block(!h.has("/run/systemd/system"), "Ce serveur ne démarre pas avec systemd, dont K3s a besoin.")
	block(!h.has("/usr/bin/nsenter"), "La commande nsenter manque sur ce serveur (paquet util-linux).")
	block(!h.has("/sys/fs/cgroup/cgroup.controllers"), "Ce serveur utilise l'ancienne version des cgroups. Kubernetes demande la version 2, par défaut depuis Debian 11 et Ubuntu 22.04.")
	enforce, _ := os.ReadFile(h.path("/sys/fs/selinux/enforce"))
	block(strings.TrimSpace(string(enforce)) == "1", "SELinux est actif : Nexora ne sait pas encore installer K3s avec lui.")
	block(h.has("/run/firewalld"), "firewalld est actif et couperait le réseau de Kubernetes. Nexora ne sait pas encore le régler.")
	busy := []string{}
	for _, p := range firewall.Listening() {
		if text := strconv.Itoa(p); slices.Contains(taken, p) && !slices.Contains(busy, text) {
			busy = append(busy, text)
		}
	}
	block(len(busy) > 0, "Des ports dont K3s a besoin sont déjà pris : "+strings.Join(busy, ", ")+".")
	// Un serveur vendu pour 2 Go en annonce un peu moins.
	block(s.Memory < 2*gib*9/10, "Kubernetes demande au moins 2 Go de mémoire.")
	block(s.Memory >= 2*gib*9/10 && s.Free < gib, "Il reste moins de 1 Go de mémoire libre. K3s en prend environ 700 Mo avant vos services.")
	block(s.Disk < 5*gib, "Il reste moins de 5 Go de disque.")
	warn(s.Free >= gib && s.Free < 2*gib, "Il reste moins de 2 Go de mémoire libre : prévoyez peu de services dans Kubernetes.")
	warn(s.CPUs < 2, "Kubernetes est prévu pour au moins 2 processeurs.")
	warn(s.Disk >= 5*gib && s.Disk < 15*gib, "Il reste peu de disque. Kubernetes garde ses propres images, à part de celles de Docker.")
	warn(h.ufw(), "ufw est actif : Nexora y autorisera les deux plages d'adresses de Kubernetes.")

	pods, virtual, ok := ranges(append(used, local()...))
	block(!ok, "Aucune plage d'adresses n'est libre pour le réseau de Kubernetes.")
	s.Pods, s.Virtual = pods, virtual
	return s, nil
}

func (h *host) ufw() bool {
	conf, _ := os.ReadFile(h.path("/etc/ufw/ufw.conf"))
	return regexp.MustCompile(`(?m)^ENABLED=yes`).Match(conf)
}

func memory(text string) (total, free int64) {
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = n << 10
		case "MemAvailable:":
			free = n << 10
		}
	}
	return total, free
}

// local liste les adresses des interfaces du serveur.
func local() []netip.Prefix {
	list, _ := net.InterfaceAddrs()
	out := []netip.Prefix{}
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// ranges choisit deux plages qui ne gênent aucun réseau du serveur, en
// commençant par celles que K3s prend d'habitude.
func ranges(used []netip.Prefix) (pods, virtual string, ok bool) {
	for n := 42; n < 250; n += 10 {
		a := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(n), 0, 0}), 16)
		b := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(n + 1), 0, 0}), 16)
		if !slices.ContainsFunc(used, func(u netip.Prefix) bool { return u.Overlaps(a) || u.Overlaps(b) }) {
			return a.String(), b.String(), true
		}
	}
	return "", "", false
}
