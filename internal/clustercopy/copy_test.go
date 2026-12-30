package clustercopy

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	if err := Run(from, to, true, time.Now(), io.Discard); err == nil {
		t.Fatal("une copie vide est acceptée")
	}
	_ = os.MkdirAll(filepath.Join(from, "raft", "wal"), 0o700)
	_ = os.WriteFile(filepath.Join(from, "raft", "wal", "0.wal"), []byte("journal"), 0o600)
	_ = os.WriteFile(filepath.Join(to, "autre.txt"), nil, 0o600)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 9 {
		if err := Run(from, to, true, start.AddDate(0, 0, i), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	list, err := copies(to)
	if err != nil || len(list) != keep || !list[0].At.Equal(start.AddDate(0, 0, 8)) {
		t.Fatalf("copies : %+v (%v)", list, err)
	}
	if files, _ := os.ReadDir(to); len(files) != keep+1 {
		t.Errorf("fichiers restants : %v", files)
	}
	f, _ := os.Open(filepath.Join(to, list[0].Name))
	defer f.Close()
	zip, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for in := tar.NewReader(zip); ; {
		h, err := in.Next()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(in)
		found[h.Name] = string(data)
	}
	if found["swarm/raft/wal/0.wal"] != "journal" {
		t.Errorf("archive : %v", found)
	}
}
