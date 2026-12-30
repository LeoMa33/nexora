// Package term fait passer un terminal de proche en proche : conteneur, agent,
// serveur, navigateur. Un message binaire porte des caractères, un message
// texte une consigne (taille, ou fin).
package term

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	beat    = 20 * time.Second // signe de vie
	patient = 50 * time.Second // au-delà, l'autre bout est perdu
	piece   = 16 << 10
	// Au-delà, un message n'est pas une frappe au clavier ni un collage.
	largest = 1 << 20
	mark    = "\x1b]9001;"
)

// NoShell est le refus d'un conteneur sans interpréteur de commandes.
const NoShell = core.Refusal("Ce conteneur n'a pas de terminal : son image ne contient pas d'interpréteur de commandes (sh).")

// Command lance bash s'il existe, sinon sh. Il annonce d'abord son numéro :
// fermer la connexion n'arrête pas le programme, il faudra le faire par ce numéro.
var Command = []string{"sh", "-c", `printf '\033]9001;%s\007' $$; TERM=xterm-256color; export TERM; command -v bash >/dev/null 2>&1 && exec bash; exec sh`}

// Reap arrête le terminal qui porte ce numéro, et ce qu'il avait au premier plan.
func Reap(pid string) []string {
	return []string{"sh", "-c", `kill -HUP "$1" 2>/dev/null || exit 0; sleep 1; kill -KILL "$1" 2>/dev/null; exit 0`, "sh", pid}
}

// Greet lit le numéro annoncé par Command.
func Greet(r *bufio.Reader) (string, error) {
	var got []byte
	for len(got) < 4096 {
		b, err := r.ReadByte()
		if err != nil {
			return "", NoShell
		}
		if b != '\a' {
			got = append(got, b)
			continue
		}
		if _, pid, ok := bytes.Cut(got, []byte(mark)); ok && len(pid) > 0 && len(bytes.Trim(pid, "0123456789")) == 0 {
			return string(pid), nil
		}
	}
	return "", NoShell
}

type note struct {
	Size *core.TermSize `json:"size,omitempty"`
	End  *string        `json:"end,omitempty"`
}

// link est un bout de la connexion. Un seul message part à la fois.
type link struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func newLink(ws *websocket.Conn) *link {
	ws.SetReadLimit(largest)
	l := &link{ws: ws}
	l.alive()
	ws.SetPongHandler(func(string) error { l.alive(); return nil })
	answer := ws.PingHandler()
	ws.SetPingHandler(func(s string) error { l.alive(); return answer(s) })
	return l
}

func (l *link) alive() { _ = l.ws.SetReadDeadline(time.Now().Add(patient)) }

func (l *link) send(kind int, data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.ws.SetWriteDeadline(time.Now().Add(patient))
	return l.ws.WriteMessage(kind, data)
}

func (l *link) say(n note) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return l.send(websocket.TextMessage, data)
}

// Refuse annonce au navigateur pourquoi le terminal ne s'ouvre pas : il ne peut
// pas lire le corps d'une réponse d'erreur.
func Refuse(ws *websocket.Conn, why string) {
	_ = newLink(ws).say(note{End: &why})
	_ = ws.Close()
}

// Serve relie un terminal à une connexion jusqu'à la fin de l'un ou de l'autre.
// valid est vérifié à chaque signe de vie ; il rend la raison de couper, ou rien.
func Serve(ctx context.Context, ws *websocket.Conn, sh core.Shell, valid func(quiet time.Duration) string) {
	l := newLink(ws)
	var once sync.Once
	stop := func() { once.Do(func() { _ = sh.Close(); _ = ws.Close() }) }
	defer stop()
	defer context.AfterFunc(ctx, stop)()

	var (
		mu   sync.Mutex
		last = time.Now()
	)
	go func() {
		tick := time.NewTicker(beat)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			mu.Lock()
			quiet := time.Since(last)
			mu.Unlock()
			if why := valid(quiet); why != "" {
				_ = l.say(note{End: &why})
				stop()
				return
			}
			if l.send(websocket.PingMessage, nil) != nil {
				stop()
				return
			}
		}
	}()
	go func() {
		defer stop()
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			l.alive()
			if kind == websocket.BinaryMessage {
				mu.Lock()
				last = time.Now()
				mu.Unlock()
				if _, err := sh.Write(data); err != nil {
					return
				}
				continue
			}
			var n note
			if json.Unmarshal(data, &n) == nil && n.Size != nil {
				_ = sh.Resize(n.Size.Sound())
			}
		}
	}()
	buf := make([]byte, piece)
	for {
		n, err := sh.Read(buf)
		if n > 0 && l.send(websocket.BinaryMessage, buf[:n]) != nil {
			return
		}
		if err != nil {
			why := ""
			var refusal core.Refusal
			if errors.As(err, &refusal) {
				why = refusal.Error()
			} else if !errors.Is(err, io.EOF) {
				why = "La connexion au conteneur a été coupée."
			}
			_ = l.say(note{End: &why})
			return
		}
	}
}

// remote est un terminal tenu par un autre programme de Nexora.
type remote struct {
	*link
	rest []byte
}

// Dial ouvre le terminal servi à cette adresse. La réponse n'est rendue que si
// l'autre bout a refusé d'ouvrir ; son corps est alors à fermer.
func Dial(ctx context.Context, d *websocket.Dialer, at string) (core.Shell, *http.Response, error) {
	ws, res, err := d.DialContext(ctx, at, nil)
	if err != nil {
		return nil, res, err
	}
	return &remote{link: newLink(ws)}, nil, nil
}

func (r *remote) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		kind, data, err := r.ws.ReadMessage()
		if err != nil {
			return 0, err
		}
		r.alive()
		if kind == websocket.BinaryMessage {
			r.rest = data
			continue
		}
		var n note
		if json.Unmarshal(data, &n) == nil && n.End != nil {
			if *n.End != "" {
				return 0, core.Refusal(*n.End)
			}
			return 0, io.EOF
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (r *remote) Write(p []byte) (int, error)  { return len(p), r.send(websocket.BinaryMessage, p) }
func (r *remote) Resize(s core.TermSize) error { return r.say(note{Size: &s}) }
func (r *remote) Close() error                 { return r.ws.Close() }
