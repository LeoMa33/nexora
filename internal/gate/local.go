package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// LocalDir est le dossier partagé entre l'accès local et ses relais. Chaque
// relais y pose le fichier socket « <port>.sock ».
const LocalDir = "/run/nexora-local"

const scanEvery = 2 * time.Second

func socketFile(dir string, port int) string { return filepath.Join(dir, strconv.Itoa(port)+".sock") }
func stateFile(dir string, port int) string  { return filepath.Join(dir, strconv.Itoa(port)+".etat") }

// Local ouvre sur 127.0.0.1 un port par relais présent dans le dossier, et le
// referme quand le relais s'en va. Il note dans « <port>.etat » pourquoi un
// port ne s'ouvre pas ; le fichier est vide quand tout va bien.
func Local(ctx context.Context, dir string) {
	opened := map[int]net.Listener{}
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
		for port, l := range opened {
			if !found[port] {
				l.Close()
				delete(opened, port)
				_ = os.Remove(stateFile(dir, port))
			}
		}
		for port := range found {
			if opened[port] != nil {
				continue
			}
			l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			note := ""
			switch {
			case errors.Is(err, syscall.EADDRINUSE):
				note = fmt.Sprintf("Le port %d est déjà pris sur le serveur.", port)
			case err != nil:
				note = err.Error()
			default:
				opened[port] = l
				go func() { _ = serve(ctx, l, socketFile(dir, port)) }()
			}
			_ = os.WriteFile(stateFile(dir, port), []byte(note), 0o600)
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

func relays(dir string) (map[int]bool, error) {
	list, err := os.ReadDir(dir)
	found := map[int]bool{}
	for _, e := range list {
		name, ok := strings.CutSuffix(e.Name(), ".sock")
		if port, err := strconv.Atoi(name); ok && err == nil && port >= 1024 && port <= 65535 {
			found[port] = true
		}
	}
	return found, err
}

// Relay transmet ce qui arrive sur un fichier socket, ou sur un port si socket
// est vide, vers un service. Il tourne dans le réseau de ce service.
func Relay(ctx context.Context, dir string, port int, target string) error {
	network, address := "tcp", ":"+strconv.Itoa(port)
	if dir != "" {
		network, address = "unix", socketFile(dir, port)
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
	slog.Info("relais prêt", "port", port, "cible", target)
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
func Check(ctx context.Context, dir string, port int, target string) error {
	if dir != "" {
		note, err := os.ReadFile(stateFile(dir, port))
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
