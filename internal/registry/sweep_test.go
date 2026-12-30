package registry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func hash(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func TestRoom(t *testing.T) {
	disk := "version: 0.1\nstorage:\n  filesystem:\n    rootdirectory: /var/lib/registry/\n"
	for _, c := range []struct {
		name, config string
		env          []string
		want         string
		refused      bool
	}{
		{"par défaut", disk, nil, "/var/lib/registry", false},
		{"dossier changé", disk, []string{"REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY=/data"}, "/data", false},
		{"suppression permise", disk, []string{"REGISTRY_STORAGE_DELETE_ENABLED=true"}, "/var/lib/registry", false},
		{"s3 dans le fichier", "storage:\n  s3:\n    bucket: x\n", nil, "", true},
		{"s3 par variable", disk, []string{"REGISTRY_STORAGE=s3"}, "", true},
		{"s3 par réglage", disk, []string{"REGISTRY_STORAGE_S3_BUCKET=x"}, "", true},
		{"illisible", "storage: [", nil, "", true},
	} {
		got, err := Room([]byte(c.config), c.env)
		if got != c.want || (err != nil) != c.refused {
			t.Errorf("%s : %q, %v", c.name, got, err)
		}
	}
}

func TestSafe(t *testing.T) {
	for text, want := range map[string]bool{
		"registry github.com/docker/distribution v2.8.3\n":          false,
		"registry github.com/distribution/distribution/v3 3.1.5":    true,
		"registry github.com/distribution/distribution/v3 v3.0.0\n": true,
		"registry x (devel)": false,
		"":                   false,
	} {
		if _, ok := Safe(text); ok != want {
			t.Errorf("%q : %v", text, ok)
		}
	}
}

func TestReadSweep(t *testing.T) {
	v2 := "equipe/site\nequipe/site: marking manifest " + hash("a") + "\nequipe/site: marking blob " + hash("b") +
		"\nmanifest eligible for deletion: " + hash("c") + "\n\n2 blobs marked, 1 blobs and 1 manifests eligible for deletion\nblob eligible for deletion: " + hash("d") + "\n"
	v3 := "equipe/site\nmanifest eligible for deletion: {equipe/site " + hash("c") + " [1.0]}\nlayer link eligible for deletion: equipe/site, " + hash("e") +
		"\nblob eligible for deletion: " + hash("d") + "\n"
	for name, text := range map[string]string{"v2": v2, "v3": v3} {
		blobs, images := ReadSweep(text)
		if !reflect.DeepEqual(blobs, []string{hash("d")}) || !reflect.DeepEqual(images, []string{"equipe/site@" + hash("c")}) {
			t.Errorf("%s : %v %v", name, blobs, images)
		}
	}
}

func TestInUse(t *testing.T) {
	got := InUse([]core.Service{{Digest: hash("a"), Previous: "x@" + hash("b"), Releases: []core.Release{{Digest: hash("a")}, {Image: "x@" + hash("c")}}}, {Image: "nginx"}})
	if !reflect.DeepEqual(got, []string{hash("a"), hash("b"), hash("c")}) {
		t.Error(got)
	}
}

func TestServeMeasure(t *testing.T) {
	root := t.TempDir()
	for c, size := range map[string]int{"a": 10, "b": 32} {
		dir := filepath.Join(root, blobDir, strings.Repeat(c, 2), strings.Repeat(c, 64))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "data"), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for dir, want := range map[string][2]int64{root: {10, 42}, filepath.Join(root, "vide"): {}} {
		var out bytes.Buffer
		if err := ServeMeasure(dir, strings.NewReader(hash("a")+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		var m Measure
		if err := json.Unmarshal(out.Bytes(), &m); err != nil || [2]int64{m.Asked, m.Total} != want {
			t.Errorf("%s : %v %v", dir, m, err)
		}
	}
}

func TestNames(t *testing.T) {
	root := t.TempDir()
	put := func(p string) {
		p = filepath.Join(root, repoDir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hex := strings.Repeat("a", 64)
	put("equipe/_layers/sha256/x/link") // vide, mais « equipe/site » vit dessous
	put("equipe/site/_manifests/tags/1/current/link")
	put("equipe/site/_manifests/revisions/sha256/" + hex + "/link")
	put("cours/reste/_manifests/revisions/sha256/" + hex + "/link")
	put("cours/fini/_uploads/x")
	list, err := bare(root)
	if err != nil {
		t.Fatal(err)
	}
	m := Measure{Bare: list}
	if got := m.Hollow(nil); !reflect.DeepEqual(got, []string{"cours/fini", "equipe"}) {
		t.Error(got)
	}
	if got := m.Hollow([]string{"cours/reste@sha256:" + hex}); !reflect.DeepEqual(got, []string{"cours/fini", "cours/reste", "equipe"}) {
		t.Error(got)
	}
	// Une image qui a encore quelque chose reste, même demandée.
	if err := DropNames(root, strings.NewReader("equipe\nequipe/site\ncours/reste\ncours/fini")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"equipe/_layers": false, "equipe/site/_manifests": true, "cours/reste": true, "cours/fini": false} {
		if _, err := os.Stat(filepath.Join(root, repoDir, p)); (err == nil) != want {
			t.Errorf("%s : %v", p, err)
		}
	}
	if DropNames(root, strings.NewReader("../blobs")) == nil {
		t.Error("un chemin qui sort du registre doit être refusé")
	}
}
