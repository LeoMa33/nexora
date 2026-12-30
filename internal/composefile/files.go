// Package composefile lit et modifie les réglages d'un service dans un fichier
// Compose. Seules les lignes du réglage changé sont réécrites : le reste du
// fichier, commentaires compris, ne bouge pas.
package composefile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/LeoMa33/nexora/internal/core"
)

const maxFile = 1 << 20

// WriteOrder remplace un fichier, s'il n'a pas changé depuis sa lecture.
type WriteOrder struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// Serve tourne dans un conteneur jetable, qui ne voit que les dossiers du projet.
func Serve(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("indiquez une commande")
	}
	switch args[0] {
	case "read":
		list := []core.SourceFile{}
		for _, p := range args[1:] {
			text, err := read(p)
			if err != nil {
				return err
			}
			list = append(list, core.SourceFile{Path: p, Text: text})
		}
		return json.NewEncoder(out).Encode(list)
	case "write":
		var o WriteOrder
		if err := json.NewDecoder(in).Decode(&o); err != nil {
			return err
		}
		return replace(o)
	}
	return errors.New("commande inconnue")
}

func read(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return "", fmt.Errorf("%s n'est pas un fichier Compose lisible", path)
	}
	b, err := os.ReadFile(path)
	return string(b), err
}

// replace écrit à côté puis met en place : le fichier n'est jamais à moitié
// écrit. Le propriétaire et les droits restent les mêmes.
func replace(o WriteOrder) (err error) {
	path, err := filepath.EvalSymlinks(o.Path)
	if err != nil {
		return err
	}
	now, err := read(path)
	if err != nil {
		return err
	}
	if now != o.Old {
		return errors.New("le fichier vient d'être modifié")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nexora-*")
	if err != nil {
		return err
	}
	defer func() {
		if rerr := os.Remove(tmp.Name()); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
	}()
	_, err = io.Copy(tmp, bytes.NewReader([]byte(o.New)))
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		err = errors.Join(err, tmp.Chown(int(s.Uid), int(s.Gid)))
	}
	if err = errors.Join(err, tmp.Chmod(info.Mode().Perm()), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
