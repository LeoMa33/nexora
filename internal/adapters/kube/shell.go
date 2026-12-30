package kube

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/term"
)

// OpenShell ouvre un terminal dans un pod de ce service.
func (r *Reader) OpenShell(ctx context.Context, id, replica string, size core.TermSize) (core.Shell, error) {
	s, l, err := r.find(id)
	if err != nil {
		return nil, err
	}
	gone := core.Refusal("Cette réplique ne tourne plus. Choisissez-en une autre.")
	// Le pod doit appartenir au service demandé, pas seulement exister.
	list, err := s.api.CoreV1().Pods(l.ns).List(ctx, metav1.ListOptions{LabelSelector: l.selector, FieldSelector: "metadata.name=" + replica})
	if err != nil {
		return nil, refusalOf(err)
	}
	name := mainContainer(l.template).Name
	var pod *corev1.Pod
	for i := range list.Items {
		if list.Items[i].Name == replica && runs(list.Items[i], name) {
			pod = &list.Items[i]
		}
	}
	if pod == nil {
		return nil, gone
	}
	ws, err := s.launch(ctx, l.ns, replica, url.Values{"container": {name}, "command": term.Command, "stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}})
	if err != nil {
		return nil, err
	}
	sh := &shell{s: s, ns: l.ns, pod: replica, box: name, ws: ws}
	sh.in = bufio.NewReader(source{sh})
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	_ = sh.Resize(size)
	if sh.pid, err = term.Greet(sh.in); err != nil {
		ws.Close()
		return nil, err
	}
	return sh, nil
}

type shell struct {
	s            *session
	ns, pod, box string
	pid          string
	ws           *websocket.Conn
	in           *bufio.Reader
	rest         []byte
	mu           sync.Mutex // un seul message part à la fois
	over         atomic.Bool
}

// source rend la sortie du programme, débarrassée de l'octet de canal.
type source struct{ *shell }

func (s source) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		_, msg, err := s.ws.ReadMessage()
		if err != nil {
			return 0, err
		}
		if len(msg) == 0 {
			continue
		}
		switch msg[0] {
		case chanOut:
			s.rest = msg[1:]
		case chanEnd:
			s.over.Store(true)
			return 0, io.EOF
		}
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *shell) Read(p []byte) (int, error) { return s.in.Read(p) }

func (s *shell) send(channel byte, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ws.WriteMessage(websocket.BinaryMessage, append([]byte{channel}, data...))
}

func (s *shell) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0; {
		n := min(piece, len(rest))
		if err := s.send(chanIn, rest[:n]); err != nil {
			return 0, err
		}
		rest = rest[n:]
	}
	return len(p), nil
}

func (s *shell) Resize(size core.TermSize) error {
	data, err := json.Marshal(map[string]uint16{"Width": size.Cols, "Height": size.Rows})
	if err != nil {
		return err
	}
	return s.send(chanSize, data)
}

// Close arrête le programme : le cluster le laisserait tourner sans personne.
func (s *shell) Close() error {
	err := s.ws.Close()
	if s.over.Load() {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = s.s.run(ctx, s.ns, s.pod, s.box, term.Reap(s.pid), nil, 4096)
	return err
}
