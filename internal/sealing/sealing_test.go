package sealing

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestSeal(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, 400<<10)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string][]byte{"0": []byte("mot de passe\n"), "1": big} {
		if err := os.WriteFile(filepath.Join(dir, name), value, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := seal(dir, key.Public(), &out); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte("mot de passe")) {
		t.Fatal("la valeur est lisible")
	}
	got, err := key.Open(out.String())
	if err != nil || string(got["0"]) != "mot de passe\n" || !bytes.Equal(got["1"], big) {
		t.Fatalf("valeurs perdues : %v", err)
	}
	other, _ := NewKey()
	if _, err := other.Open(out.String()); err == nil {
		t.Fatal("une autre clé ouvre la réponse")
	}
}
