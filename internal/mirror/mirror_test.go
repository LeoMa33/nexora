package mirror

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	check(t, err)
	return string(b)
}

func TestCopy(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	at := func(root string, name ...string) string { return filepath.Join(append([]string{root}, name...)...) }
	check(t, os.MkdirAll(at(from, "data", "vide"), 0o750))
	check(t, os.WriteFile(at(from, "data", "a"), []byte("un"), 0o640))
	check(t, os.Link(at(from, "data", "a"), at(from, "data", "b")))
	check(t, os.Symlink("a", at(from, "data", "lien")))
	check(t, syscall.Mkfifo(at(from, "tube"), 0o600))
	hole, err := os.Create(at(from, "trou"))
	check(t, err)
	_, err = hole.WriteAt([]byte("fin"), 64<<20)
	check(t, err)
	check(t, hole.Close())
	old := time.Unix(1_600_000_000, 123_456_789)
	check(t, os.Chtimes(at(from, "data", "a"), old, old))
	check(t, syscall.Chmod(at(from, "data"), 0o2750))

	// Des restes d'une copie d'essai, dont un fichier devenu dossier.
	check(t, os.MkdirAll(at(to, "tube"), 0o700))
	check(t, os.WriteFile(at(to, "ancien"), []byte("x"), 0o600))
	check(t, Copy(from, to, func(int) {}))

	if read(t, at(to, "data", "a")) != "un" || read(t, at(to, "data", "lien")) != "un" {
		t.Fatal("contenu différent")
	}
	if _, err := os.Lstat(at(to, "ancien")); err == nil {
		t.Fatal("un fichier absent de la source est resté")
	}
	a, _ := stat(at(to, "data", "a"))
	b, _ := stat(at(to, "data", "b"))
	if a.Ino != b.Ino || a.Mtim.Nano() != old.UnixNano() || a.Mode&0o7777 != 0o640 {
		t.Fatalf("a %+v, b %+v", a, b)
	}
	if d, _ := stat(at(to, "data")); d.Mode&0o7777 != 0o2750 {
		t.Fatalf("droits du dossier %o", d.Mode)
	}
	if p, _ := stat(at(to, "tube")); p.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		t.Fatal("le tube n'est pas recopié")
	}
	src, _ := stat(at(from, "trou"))
	dst, _ := stat(at(to, "trou"))
	if dst.Size != src.Size || dst.Blocks > src.Blocks+16 {
		t.Fatalf("trous perdus : %d blocs au lieu de %d", dst.Blocks, src.Blocks)
	}

	// Modifié des deux côtés : la source l'emporte, même à taille égale.
	check(t, os.WriteFile(at(from, "seul"), []byte("vrai"), 0o600))
	check(t, Copy(from, to, func(int) {}))
	check(t, os.WriteFile(at(to, "seul"), []byte("faux"), 0o600))
	check(t, os.Remove(at(from, "data", "b")))
	check(t, Copy(from, to, func(int) {}))
	if read(t, at(to, "seul")) != "vrai" {
		t.Fatal("la copie d'essai a gardé ses changements")
	}
	if _, err := os.Lstat(at(to, "data", "b")); err == nil {
		t.Fatal("un fichier effacé de la source est resté")
	}
	size, err := Measure(from)
	check(t, err)
	if size.File || size.Bytes == 0 {
		t.Fatalf("mesure %+v", size)
	}
}
