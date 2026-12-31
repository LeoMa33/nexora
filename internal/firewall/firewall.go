// Package firewall ferme des ports du serveur. Il tourne dans un conteneur à
// part, « nexora_hote », seul à pouvoir changer les règles réseau du serveur.
package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Dir est le dossier des réglages, dans le conteneur.
	Dir = "/save"
	// trial est le temps laissé à Nexora pour prouver qu'il vous joint encore.
	trial = 30 * time.Second
	every = 5 * time.Second
)

// settings est écrit sur le serveur : les règles reviennent après un redémarrage.
type settings struct {
	Closed []core.PortRef `json:"closed"`
	// Until et Before existent le temps d'un essai.
	Until  *time.Time     `json:"until,omitempty"`
	Before []core.PortRef `json:"before,omitempty"`
	Undone *time.Time     `json:"undone,omitempty"`
}

// keeper relie les réglages au noyau. Les champs changent pour les tests.
type keeper struct {
	dir     string
	now     func() time.Time
	uplinks func() []string
	ssh     func(core.PortRef) bool
	load    func([]string, []core.PortRef) error
	loaded  func() (int, error)
}

func newKeeper() *keeper {
	return &keeper{dir: Dir, now: time.Now, uplinks: hostUplinks, load: load, loaded: loaded,
		ssh: func(p core.PortRef) bool { return leadsToSSH(p, listeners(), owners()) }}
}

// change relit les réglages, les modifie et les écrit, un programme à la fois :
// la surveillance et les commandes tournent séparément.
func (k *keeper) change(edit func(*settings) (bool, error)) (settings, error) {
	return change(k.dir, "pare-feu.json", edit)
}

func change[T any](dir, file string, edit func(*T) (bool, error)) (T, error) {
	var s T
	lock, err := os.OpenFile(filepath.Join(dir, ".verrou"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return s, err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return s, err
	}
	name := filepath.Join(dir, file)
	data, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &s); err != nil {
			return s, fmt.Errorf("réglages du pare-feu illisibles : %w", err)
		}
	}
	dirty, err := edit(&s)
	if err != nil || !dirty {
		return s, err
	}
	if data, err = json.MarshalIndent(s, "", "  "); err != nil {
		return s, err
	}
	if err := os.WriteFile(name+".neuf", data, 0o600); err != nil {
		return s, err
	}
	return s, os.Rename(name+".neuf", name)
}

// enforce met le noyau d'accord avec les réglages. Il ne ferme jamais SSH, même
// si SSH a changé de port depuis.
func (k *keeper) enforce(s settings, force bool) error {
	ups := k.uplinks()
	closed := slices.DeleteFunc(slices.Clone(s.Closed), k.ssh)
	if len(ups) == 0 && len(closed) > 0 {
		return core.Refusal("Aucune interface vers Internet n'a été trouvée sur ce serveur.")
	}
	if !force {
		if n, err := k.loaded(); err == nil && n == len(ups)*len(closed) {
			return nil
		}
	}
	return k.load(ups, closed)
}

func (k *keeper) set(order []core.PortRef) error {
	for _, p := range order {
		if p.Port < 1 || p.Port > 65535 || (p.Protocol != "tcp" && p.Protocol != "udp") {
			return core.Refusal("Ce port n'existe pas.")
		}
		if k.ssh(p) {
			return core.Refusal(fmt.Sprintf("Le port %d mène à SSH : le fermer vous couperait du serveur.", p.Port))
		}
	}
	var before settings
	s, err := k.change(func(s *settings) (bool, error) {
		before = *s
		until := k.now().Add(trial)
		if s.Until == nil {
			s.Before = s.Closed
		}
		s.Closed, s.Until, s.Undone = order, &until, nil
		return true, nil
	})
	if err != nil {
		return err
	}
	if err := k.enforce(s, true); err != nil {
		_, e := k.change(func(s *settings) (bool, error) { *s = before; return true, nil })
		return errors.Join(err, e)
	}
	return nil
}

func (k *keeper) keep() error {
	_, err := k.change(func(s *settings) (bool, error) {
		if s.Until == nil {
			return false, core.Refusal("Ce changement n'a pas été confirmé à temps : les règles d'avant sont revenues.")
		}
		s.Until, s.Before = nil, nil
		return true, nil
	})
	return err
}

// tick annule un essai resté sans confirmation, puis répare les règles.
func (k *keeper) tick() error {
	undone := false
	s, err := k.change(func(s *settings) (bool, error) {
		if s.Until == nil || k.now().Before(*s.Until) {
			return false, nil
		}
		now := k.now()
		s.Closed, s.Before, s.Until, s.Undone, undone = s.Before, nil, nil, &now, true
		return true, nil
	})
	if err != nil {
		return err
	}
	if undone {
		slog.Warn("changement du pare-feu annulé, faute de confirmation")
	}
	return k.enforce(s, undone)
}

// Run garde les règles en place, y compris après un redémarrage du serveur.
func Run(ctx context.Context) error {
	k, w, last := newKeeper(), newWarden(), ""
	slog.Info("pare-feu en place", "interfaces", k.uplinks())
	for {
		problem := ""
		if err := errors.Join(k.tick(), w.tick(ctx)); err != nil {
			problem = err.Error()
		}
		if problem != last && problem != "" {
			slog.Error("tenir le pare-feu", "erreur", problem)
		}
		last = problem
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// Answer est la réponse d'une commande passée au conteneur.
type Answer struct {
	Refused  string        `json:"refused,omitempty"`
	Firewall core.Firewall `json:"firewall"`
	Exits    Exits         `json:"exits"`
	// Found donne les adresses des noms demandés.
	Found map[string][]string `json:"found,omitempty"`
}

// Serve exécute une commande et écrit sa réponse.
func Serve(command string, in io.Reader, out io.Writer) error {
	k := newKeeper()
	var a Answer
	var err error
	switch command {
	case "exits":
		a.Exits, err = newWarden().serve(in)
	case "resolve":
		var hosts []string
		if err = json.NewDecoder(in).Decode(&hosts); err == nil {
			a.Found = lookup(context.Background(), hosts)
		}
	default:
		err = k.serve(command, in, &a.Firewall)
	}
	var refusal core.Refusal
	if errors.As(err, &refusal) {
		a.Refused, err = refusal.Error(), nil
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

func (k *keeper) serve(command string, in io.Reader, out *core.Firewall) error {
	switch command {
	case "status":
		s, err := k.change(func(*settings) (bool, error) { return false, nil })
		if err != nil {
			return err
		}
		ups := k.uplinks()
		*out = core.Firewall{Active: true, Interfaces: ups, Ports: openPorts(addresses(ups)), Closed: s.Closed, Trial: s.Until, Undone: s.Undone}
		if out.Closed == nil {
			out.Closed = []core.PortRef{}
		}
		if err := k.enforce(s, false); err != nil {
			out.Problem = err.Error()
		}
		return nil
	case string(core.FirewallSet):
		var o core.FirewallOrder
		if err := json.NewDecoder(in).Decode(&o); err != nil {
			return err
		}
		return k.set(o.Closed)
	case string(core.FirewallKeep):
		return k.keep()
	case "clear":
		// Les réglages restent, pour les retrouver à la prochaine activation.
		return errors.Join(k.load(nil, nil), loadExits(nil, nil))
	}
	return errors.New("commande inconnue : " + command)
}
