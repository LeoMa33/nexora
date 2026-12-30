package kube

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/gate"
)

// TestLive lit un vrai cluster. NEXORA_KUBE donne l'accès, en JSON.
func TestLive(t *testing.T) {
	raw := os.Getenv("NEXORA_KUBE")
	if raw == "" {
		t.Skip("aucun cluster d'essai")
	}
	var a core.KubeAccess
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	go func() { _ = gate.Out(t.Context(), dir) }()
	time.Sleep(200 * time.Millisecond)
	r := New(dir)
	if err := r.LinkKube(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	time.Sleep(12 * time.Second)
	k, usage := r.Snapshot()
	b, _ := json.MarshalIndent(k, "", " ")
	u, _ := json.Marshal(usage)
	t.Logf("%s\n%s", b, u)
	for _, s := range k.Services {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		n := 0
		err := r.Logs(ctx, s.ID, core.LogOptions{Tail: 3}, func(l core.LogLine) error { n++; return nil })
		t.Log(s.Name, s.State, s.Issue, n, err)
		cancel()
	}
}
