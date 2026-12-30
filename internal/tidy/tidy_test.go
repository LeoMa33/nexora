package tidy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "anciens"), 0o700); err != nil {
		t.Fatal(err)
	}
	two := "# Tenu à jour\n\nservices:\n  web:\n    image: a:1\n    environment:\n      CLE: secrete\n  db:\n    image: b:1\n"
	files := map[string]string{
		"site.yml":                             two,
		"autre.yml":                            two,
		"anciens/site.2026-01-02-030405.yml":   two,
		"anciens/site.b.2026-01-02-030405.yml": two, // la stack « site.b »
		"anciens/site.2026-01-01-030405.yml":   "services:\n  web:\n    image: a:0\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(dir, "site", "web"); err != nil {
		t.Fatal(err)
	}
	for name := range files {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if name == "anciens/site.2026-01-01-030405.yml" {
			if !os.IsNotExist(err) {
				t.Errorf("%s reste alors qu'il ne décrit plus rien", name)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		other := name == "autre.yml" || strings.Contains(name, "site.b")
		if strings.Contains(string(b), "secrete") != other || !strings.Contains(string(b), "b:1") {
			t.Errorf("%s : %s", name, b)
		}
	}
}
