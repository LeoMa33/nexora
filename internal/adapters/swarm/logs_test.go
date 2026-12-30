package swarm

import (
	"sync"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestLines(t *testing.T) {
	var got []core.LogLine
	w := &lineWriter{stream: "stdout", mu: &sync.Mutex{}, emit: func(l core.LogLine) error { got = append(got, l); return nil }}
	for _, part := range []string{
		"2026-12-30T00:28:19.5Z com.docker.swarm.node.id=n,com.docker.swarm.task.id=t1 GET /pa", "ge 200\r\n",
		"2026-12-30T00:28:20Z sans détails\nligne brute\n",
	} {
		if n, err := w.Write([]byte(part)); err != nil || n != len(part) {
			t.Fatalf("écriture : %d %v", n, err)
		}
	}
	if len(got) != 3 {
		t.Fatalf("attendu 3 lignes, reçu %d", len(got))
	}
	if got[0].Text != "GET /page 200" || got[0].TaskID != "t1" || got[0].At.IsZero() {
		t.Errorf("ligne coupée en deux mal lue : %+v", got[0])
	}
	if got[1].Text != "sans détails" || got[1].TaskID != "" {
		t.Errorf("ligne sans détails mal lue : %+v", got[1])
	}
	if got[2].Text != "ligne brute" {
		t.Errorf("ligne brute mal lue : %+v", got[2])
	}
}
