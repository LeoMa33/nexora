package pki

import (
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func files(t *testing.T) (agent, server string) {
	t.Helper()
	b, err := Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	agent, server = filepath.Join(dir, "agent.pem"), filepath.Join(dir, "server.pem")
	for path, data := range map[string][]byte{agent: b.Agent, server: b.Server} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return agent, server
}

// talk tente un échange complet entre l'agent et un client.
func talk(t *testing.T, agent, client *tls.Config) error {
	t.Helper()
	l, err := tls.Listen("tcp", "127.0.0.1:0", agent)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if c, err := l.Accept(); err == nil {
			_, _ = c.Write([]byte("ok"))
			_ = c.Close()
		}
	}()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", l.Addr().String(), client)
	if err != nil {
		return err
	}
	defer c.Close()
	// En TLS 1.3, le refus d'un certificat client n'arrive qu'à la première lecture.
	_, err = c.Read(make([]byte, 2))
	return err
}

func TestOnlyTheServerReachesTheAgent(t *testing.T) {
	agentFile, serverFile := files(t)
	agent, err := AgentConfig(agentFile)
	if err != nil {
		t.Fatal(err)
	}
	server, err := ServerConfig(serverFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := talk(t, agent, server); err != nil {
		t.Fatalf("le serveur doit être accepté : %v", err)
	}

	anonymous := server.Clone()
	anonymous.Certificates = nil
	if talk(t, agent, anonymous) == nil {
		t.Fatal("un client sans certificat doit être refusé")
	}

	_, other := files(t)
	stranger, err := ServerConfig(other)
	if err != nil {
		t.Fatal(err)
	}
	stranger.InsecureSkipVerify = true // seul le refus par l'agent est testé
	if talk(t, agent, stranger) == nil {
		t.Fatal("le certificat d'une autre installation doit être refusé")
	}
}
