package gate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// LocalDir est le dossier partagé entre l'accès local et ses relais. Chaque
// relais y pose le fichier socket « <port>.sock », ou « <adresse>_<port>.sock »
// quand il s'adresse à Kubernetes.
const LocalDir = "/run/nexora-local"

const scanEvery = 2 * time.Second

// Door est un port du serveur ouvert par un relais. At est vide pour 127.0.0.1.
type Door struct {
	At   string
	Port int
}

func (d Door) name() string {
	if d.At == "" {
		return strconv.Itoa(d.Port)
	}
	return d.At + "_" + strconv.Itoa(d.Port)
}
func (d Door) address() string {
	return net.JoinHostPort(cmp.Or(d.At, "127.0.0.1"), strconv.Itoa(d.Port))
}
func (d Door) socket(dir string) string { return filepath.Join(dir, d.name()+".sock") }
func (d Door) state(dir string) string  { return filepath.Join(dir, d.name()+".etat") }

func parseDoor(name string) (Door, bool) {
	at, text, ok := strings.Cut(name, "_")
	if !ok {
		at, text = "", name
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1024 || port > 65535 {
		return Door{}, false
	}
	if at != "" {
		// Jamais une adresse publique : le relais serait ouvert à Internet.
		if a, err := netip.ParseAddr(at); err != nil || !a.IsPrivate() {
			return Door{}, false
		}
	}
	return Door{at, port}, true
}

// inner n'accepte que les adresses privées : celles des pods et des conteneurs.
type inner struct{ net.Listener }

func (l inner) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if a, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil && a.Addr().Unmap().IsPrivate() {
			return c, nil
		}
		c.Close()
	}
}

// Local ouvre sur le serveur un port par relais présent dans le dossier, et le
// referme quand le relais s'en va. Il note dans « <port>.etat » pourquoi un
// port ne s'ouvre pas ; le fichier est vide quand tout va bien.
func Local(ctx context.Context, dir string) {
	opened := map[Door]net.Listener{}
	if old, err := filepath.Glob(filepath.Join(dir, "*.etat")); err == nil {
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
	for {
		found, err := relays(dir)
		if err != nil {
			slog.Warn("lire les accès locaux", "erreur", err)
		}
		for door, l := range opened {
			if !found[door] {
				l.Close()
				delete(opened, door)
				_ = os.Remove(door.state(dir))
			}
		}
		for door := range found {
			if opened[door] != nil {
				continue
			}
			l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", door.address())
			note := ""
			switch {
			case errors.Is(err, syscall.EADDRINUSE):
				note = fmt.Sprintf("Le port %d est déjà pris sur le serveur.", door.Port)
			case err != nil:
				note = err.Error()
			default:
				if door.At != "" {
					l = inner{l}
				}
				opened[door] = l
				go func() { _ = serve(ctx, l, door.socket(dir)) }()
			}
			_ = os.WriteFile(door.state(dir), []byte(note), 0o600)
		}
		select {
		case <-ctx.Done():
			for _, l := range opened {
				l.Close()
			}
			return
		case <-time.After(scanEvery):
		}
	}
}

func relays(dir string) (map[Door]bool, error) {
	list, err := os.ReadDir(dir)
	found := map[Door]bool{}
	for _, e := range list {
		name, ok := strings.CutSuffix(e.Name(), ".sock")
		if door, valid := parseDoor(name); ok && valid {
			found[door] = true
		}
	}
	return found, err
}

// Relay transmet ce qui arrive sur un fichier socket, ou sur un port si socket
// est vide, vers un service. Il tourne dans le réseau de ce service.
func Relay(ctx context.Context, dir string, door Door, target string) error {
	network, address := "tcp", ":"+strconv.Itoa(door.Port)
	if dir != "" {
		network, address = "unix", door.socket(dir)
		if err := os.Remove(address); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, network, address)
	if err != nil {
		return err
	}
	if dir != "" {
		if err := os.Chmod(address, 0o600); err != nil {
			return err
		}
	}
	context.AfterFunc(ctx, func() { l.Close() })
	slog.Info("relais prêt", "port", door.Port, "cible", target)
	var busy sync.WaitGroup
	defer busy.Wait()
	for {
		in, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			slog.Warn("connexion refusée", "erreur", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		busy.Go(func() {
			stop := context.AfterFunc(ctx, func() { in.Close() })
			defer stop()
			pass(in, "tcp", target)
		})
	}
}

// Check dit si un accès local marche de bout en bout, ou pourquoi il échoue.
func Check(ctx context.Context, dir string, door Door, target string) error {
	if dir != "" {
		note, err := os.ReadFile(door.state(dir))
		if err != nil {
			return errors.New("L'accès local de Nexora n'a pas encore ouvert ce port.")
		}
		if len(note) > 0 {
			return errors.New(string(note))
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		var dns *net.DNSError
		_, at, _ := net.SplitHostPort(target)
		switch {
		case errors.As(err, &dns):
			return errors.New("Le service est introuvable sur son réseau.")
		case errors.Is(err, syscall.ECONNREFUSED):
			return errors.New("Le service n'écoute pas sur le port " + at + ".")
		}
		return errors.New("Le service ne répond pas sur le port " + at + ".")
	}
	return c.Close()
}
