package probe

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

var (
	podName  = regexp.MustCompile(`pod([0-9a-f]{8}[-_][0-9a-f]{4}[-_][0-9a-f]{4}[-_][0-9a-f]{4}[-_][0-9a-f]{12})`)
	dockName = regexp.MustCompile(`[0-9a-f]{64}`)
)

// refOf lit à quel conteneur ou à quel pod appartient un programme.
func refOf(cgroup string) string {
	if m := podName.FindStringSubmatch(cgroup); m != nil {
		return "pod:" + strings.ReplaceAll(m[1], "_", "-")
	}
	if m := dockName.FindAllString(cgroup, -1); len(m) > 0 {
		return "docker:" + m[len(m)-1]
	}
	return ""
}

// inode est le numéro du réseau d'un programme.
func inode(pid string) uint64 {
	link, err := os.Readlink("/proc/" + pid + "/ns/net")
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(link, "net:["), "]"), 10, 64)
	return n
}

type found struct {
	ref   string
	pid   string
	relay bool // passage ouvert par Nexora : l'appelant est derrière
}

// discover liste les conteneurs qui ont leur propre réseau.
func discover() map[uint64]found {
	host, out := inode("self"), map[uint64]found{}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		pid := filepath.Base(d)
		id := inode(pid)
		if id == 0 || id == host || out[id].ref != "" {
			continue
		}
		b, err := os.ReadFile(d + "/cgroup")
		if err != nil {
			continue
		}
		if ref := refOf(string(b)); ref != "" {
			line, _ := os.ReadFile(d + "/cmdline")
			args := strings.Split(string(line), "\x00")
			out[id] = found{ref, pid, len(args) > 1 && filepath.Base(args[0]) == "nexora" && args[1] == "relay"}
		}
	}
	return out
}

// enter exécute do dans le réseau d'un conteneur. Le fil n'est pas rendu à Go :
// il s'arrête avec la goroutine, et personne d'autre n'hérite de ce réseau.
func enter(pid string, do func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		done <- func() error {
			f, err := os.Open("/proc/" + pid + "/ns/net")
			if err != nil {
				return err
			}
			defer f.Close()
			if err := unix.Setns(int(f.Fd()), unix.CLONE_NEWNET); err != nil {
				return fmt.Errorf("entrer dans le réseau du conteneur : %w", err)
			}
			return do()
		}()
	}()
	return <-done
}

func addresses() (out []netip.Addr) {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range list {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				out = append(out, ip.Unmap())
			}
		}
	}
	return out
}

func swap(v uint16) uint16 { return v<<8 | v>>8 }

// tap ouvre une copie des paquets du réseau courant.
func tap() (*os.File, error) {
	code, err := filter()
	if err != nil {
		return nil, err
	}
	// Le protocole n'est donné qu'une fois le filtre posé : aucun paquet non trié n'entre.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("écouter le réseau : %w", err)
	}
	prog := make([]unix.SockFilter, len(code))
	for i, c := range code {
		prog[i] = unix.SockFilter{Code: c.Op, Jt: c.Jt, Jf: c.Jf, K: c.K}
	}
	err = unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]})
	if err == nil {
		err = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS, 1)
	}
	if err == nil {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, 32<<20) // prise seulement quand la lecture a du retard
		err = unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: swap(unix.ETH_P_ALL)})
	}
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("écouter le réseau : %w", err)
	}
	return os.NewFile(uintptr(fd), "paquets"), nil
}

// listen lit les paquets d'un conteneur jusqu'à la fin de ctx. Chaque silence
// et chaque battement rend la main à idle.
func listen(ctx context.Context, f *os.File, every time.Duration, take func(packet), idle func(now time.Time, lost int)) error {
	defer f.Close()
	stop := context.AfterFunc(ctx, func() { _ = f.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	buf, oob := make([]byte, snap), make([]byte, 128)
	next := time.Now().Add(every)
	for ctx.Err() == nil {
		_ = f.SetReadDeadline(next)
		if ctx.Err() != nil {
			break
		}
		var (
			n, m int
			from unix.Sockaddr
			bad  error
		)
		// Vider la file d'un coup évite un aller-retour par paquet.
		err := raw.Read(func(fd uintptr) bool {
			for i := range 512 {
				n, m, _, from, bad = unix.Recvmsg(int(fd), buf, oob, 0)
				if bad != nil {
					return i > 0 || bad != unix.EAGAIN
				}
				link, ok := from.(*unix.SockaddrLinklayer)
				if !ok || link.Hatype == unix.ARPHRD_LOOPBACK {
					continue
				}
				p, ok := parse(buf[:n])
				if !ok {
					continue
				}
				p.out, p.at = link.Pkttype == unix.PACKET_OUTGOING, stamp(oob[:m])
				if !p.out && link.Pkttype != unix.PACKET_HOST {
					continue
				}
				take(p)
			}
			return true
		})
		if bad == unix.ENETDOWN || bad == unix.EINTR {
			bad = nil // une interface a été retirée, les autres restent
		}
		if now := time.Now(); !now.Before(next) {
			lost := 0
			_ = raw.Control(func(fd uintptr) {
				var s unix.TpacketStats
				size := uint32(unsafe.Sizeof(s))
				if _, _, e := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, unix.SOL_PACKET, unix.PACKET_STATISTICS, uintptr(unsafe.Pointer(&s)), uintptr(unsafe.Pointer(&size)), 0); e == 0 {
					lost = int(s.Drops)
				}
			})
			idle(now, lost)
			next = now.Add(every)
		}
		if err != nil && !os.IsTimeout(err) {
			return err
		}
		if bad != nil && bad != unix.EAGAIN {
			return bad
		}
	}
	return nil
}

// stamp lit l'heure donnée par le noyau, juste même si la lecture a du retard.
func stamp(oob []byte) time.Time {
	list, err := unix.ParseSocketControlMessage(oob)
	if err == nil {
		for _, m := range list {
			if m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SO_TIMESTAMPNS && len(m.Data) >= int(unsafe.Sizeof(unix.Timespec{})) {
				t := (*unix.Timespec)(unsafe.Pointer(&m.Data[0]))
				return time.Unix(t.Unix())
			}
		}
	}
	return time.Now()
}

func warn(what string, err error) { slog.Warn(what, "erreur", err) }
