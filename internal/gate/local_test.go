package gate

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal(what)
}

func TestLocal(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				data, _ := io.ReadAll(c)
				_, _ = c.Write([]byte(strings.ToUpper(string(data))))
				c.Close()
			}()
		}
	}()

	dir, port := t.TempDir(), freePort(t)
	gate, stopGate := context.WithCancel(t.Context())
	defer stopGate()
	go Local(gate, dir)
	relay, stopRelay := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Relay(relay, dir, Door{Port: port}, target.Addr().String()) }()

	until(t, "le port ne s'ouvre pas", func() bool { return Check(t.Context(), dir, Door{Port: port}, target.Addr().String()) == nil })
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("bonjour"))
	finish(c)
	if back, _ := io.ReadAll(c); string(back) != "BONJOUR" {
		t.Errorf("réponse : %q", back)
	}
	c.Close()

	stopRelay()
	if err := <-done; err != nil {
		t.Error(err)
	}
	until(t, "le port reste ouvert après le départ du relais", func() bool {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			c.Close()
		}
		return err != nil
	})
}

func TestLocalBusyPort(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port, dir := taken.Addr().(*net.TCPAddr).Port, t.TempDir()
	go Local(t.Context(), dir)
	go func() { _ = Relay(t.Context(), dir, Door{Port: port}, "127.0.0.1:1") }()
	until(t, "le port pris n'est pas signalé", func() bool {
		err := Check(t.Context(), dir, Door{Port: port}, "127.0.0.1:1")
		return err != nil && strings.Contains(err.Error(), "déjà pris")
	})
	// Le port libéré, l'accès s'ouvre sans rien refaire.
	taken.Close()
	until(t, "le port libéré ne s'ouvre pas", func() bool {
		err := Check(t.Context(), dir, Door{Port: port}, "127.0.0.1:1")
		return err != nil && strings.Contains(err.Error(), "n'écoute pas")
	})
}
