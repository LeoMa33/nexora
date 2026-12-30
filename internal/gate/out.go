package gate

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// OutDir est le dossier partagé entre l'agent, qui n'a aucun accès au réseau du
// serveur, et l'accès local, qui y est. Le serveur de Nexora ne le voit pas.
const OutDir = "/run/nexora-sortie"

// OutReady est le fichier socket par lequel l'agent joint Kubernetes.
const OutReady = "sortie.sock"

const maxTarget = 300

// Out transmet à une adresse, choisie par l'agent sur la première ligne, ce
// qu'il envoie ensuite. La réponse commence par une ligne, vide si tout va bien.
func Out(ctx context.Context, dir string) error {
	path := filepath.Join(dir, OutReady)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return err
	}
	// L'agent tourne sous un autre compte. Le dossier n'est partagé qu'avec lui.
	if err := os.Chmod(path, 0o666); err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { l.Close() })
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
		go leave(in)
	}
}

func leave(in net.Conn) {
	defer in.Close()
	_ = in.SetReadDeadline(time.Now().Add(5 * time.Second))
	// Lire octet par octet : la suite appartient déjà à la connexion chiffrée.
	target := make([]byte, 0, 64)
	for one := make([]byte, 1); ; {
		if _, err := io.ReadFull(in, one); err != nil || len(target) > maxTarget {
			return
		}
		if one[0] == '\n' {
			break
		}
		target = append(target, one[0])
	}
	_ = in.SetReadDeadline(time.Time{})
	out, err := net.DialTimeout("tcp", string(target), 5*time.Second)
	if err != nil {
		_, _ = io.WriteString(in, reason(err)+"\n")
		return
	}
	defer out.Close()
	if _, err := io.WriteString(in, "\n"); err != nil {
		return
	}
	join(in, out)
}

func reason(err error) string {
	var dns *net.DNSError
	var slow net.Error
	switch {
	case errors.As(err, &dns):
		return "cette adresse n'existe pas"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "rien n'écoute à cette adresse"
	case errors.As(err, &slow) && slow.Timeout():
		return "cette adresse ne répond pas"
	}
	return strings.ReplaceAll(err.Error(), "\n", " ")
}

// DialOut ouvre une connexion à travers Out.
func DialOut(ctx context.Context, dir, target string) (net.Conn, error) {
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", filepath.Join(dir, OutReady))
	if err != nil {
		return nil, core.Refusal("Le passage de Nexora vers le réseau du serveur est fermé. Relancez l'installation de Nexora pour l'ouvrir.")
	}
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	_, err = io.WriteString(c, target+"\n")
	said := ""
	// Octet par octet : ce qui suit la réponse appartient déjà à la connexion.
	for one := make([]byte, 1); err == nil && one[0] != '\n'; said += string(one) {
		_, err = io.ReadFull(c, one)
	}
	if said = strings.TrimSpace(said); err == nil && said != "" {
		err = errors.New(said)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, c.SetDeadline(time.Time{})
}
