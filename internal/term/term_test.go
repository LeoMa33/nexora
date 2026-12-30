package term

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestGreet(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("bruit\x1b]9001;42\a$ "))
	if pid, err := Greet(r); err != nil || pid != "42" {
		t.Fatalf("numéro %q, %v", pid, err)
	}
	if rest, _ := io.ReadAll(r); string(rest) != "$ " {
		t.Fatalf("la suite est perdue : %q", rest)
	}
	for _, s := range []string{"", "OCI runtime exec failed: sh: not found\r\n", "\x1b]9001;1 2\a", "\x1b]9001;\a"} {
		if _, err := Greet(bufio.NewReader(strings.NewReader(s))); !errors.Is(err, NoShell) {
			t.Errorf("%q accepté", s)
		}
	}
}

// echo répond ce qu'on lui écrit, et s'arrête à « exit ».
type echo struct {
	*io.PipeReader
	w      *io.PipeWriter
	size   chan core.TermSize
	closed chan struct{}
}

func (e *echo) Write(p []byte) (int, error) {
	if string(p) == "exit" {
		return len(p), e.w.Close()
	}
	return e.w.Write(p)
}
func (e *echo) Resize(s core.TermSize) error { e.size <- s; return nil }
func (e *echo) Close() error                 { close(e.closed); return e.PipeReader.Close() }

func open(t *testing.T, valid func(time.Duration) string) (*echo, core.Shell) {
	t.Helper()
	r, w := io.Pipe()
	e := &echo{r, w, make(chan core.TermSize, 1), make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		Serve(r.Context(), ws, e, valid)
	}))
	t.Cleanup(srv.Close)
	sh, _, err := Dial(t.Context(), websocket.DefaultDialer, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	return e, sh
}

func TestRelay(t *testing.T) {
	e, sh := open(t, func(time.Duration) string { return "" })
	if _, err := sh.Write([]byte("bonjour")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3) // plus petit que le message : la suite doit venir ensuite
	got := ""
	for len(got) < 7 {
		n, err := sh.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += string(buf[:n])
	}
	if got != "bonjour" {
		t.Fatalf("reçu %q", got)
	}
	_ = sh.Resize(core.TermSize{Cols: 9000, Rows: 1})
	if s := <-e.size; s.Cols != 500 || s.Rows != 5 {
		t.Fatalf("taille %+v", s)
	}
	_, _ = sh.Write([]byte("exit"))
	if _, err := sh.Read(buf); err != io.EOF {
		t.Fatalf("fin attendue, reçu %v", err)
	}
	<-e.closed
}

func TestHangUp(t *testing.T) {
	e, sh := open(t, func(time.Duration) string { return "" })
	_ = sh.Close()
	select {
	case <-e.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("le terminal survit au départ du navigateur")
	}
}
