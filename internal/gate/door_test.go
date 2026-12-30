package gate

import (
	"net"
	"testing"
	"time"
)

func TestParseDoor(t *testing.T) {
	for name, want := range map[string]Door{"8080": {Port: 8080}, "172.17.0.1_23000": {At: "172.17.0.1", Port: 23000}} {
		if d, ok := parseDoor(name); !ok || d != want || d.name() != name {
			t.Errorf("%s : %+v %v", name, d, ok)
		}
	}
	// Une adresse publique, ou toutes les adresses, ouvriraient le relais à Internet.
	for _, name := range []string{"203.0.113.4_23000", "0.0.0.0_23000", "80", "x_23000", "172.17.0.1_80"} {
		if _, ok := parseDoor(name); ok {
			t.Errorf("%s : accepté", name)
		}
	}
}

// L'agent sort par le passage, qui lui dit pourquoi une adresse ne répond pas.
func TestOut(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := target.Accept()
		if err == nil {
			_, _ = c.Write([]byte("bonjour"))
			c.Close()
		}
	}()
	dir := t.TempDir()
	go func() { _ = Out(t.Context(), dir) }()
	var c net.Conn
	for range 50 {
		if c, err = DialOut(t.Context(), dir, target.Addr().String()); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 7)
	if n, _ := c.Read(b); string(b[:n]) != "bonjour" {
		t.Fatalf("%q", b[:n])
	}
	target.Close()
	if _, err := DialOut(t.Context(), dir, target.Addr().String()); err == nil || err.Error() != "rien n'écoute à cette adresse" {
		t.Fatal(err)
	}
}
