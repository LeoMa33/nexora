// Package clustercopy copie l'état de Swarm : services, réseaux, secrets et
// certificats. Il tourne dans un conteneur jetable qui ne fait que lire ce
// dossier.
package clustercopy

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	From = "/swarm"
	To   = "/copies"
	keep = 7

	layout = "2006-01-02-150405"
)

var named = regexp.MustCompile(`^swarm-(\d{4}-\d{2}-\d{2}-\d{6})\.tar\.gz$`)

// Run fait une copie si make est vrai, puis écrit la liste des copies.
func Run(from, to string, makeOne bool, now time.Time, out io.Writer) error {
	if makeOne {
		if err := save(from, filepath.Join(to, "swarm-"+now.UTC().Format(layout)+".tar.gz")); err != nil {
			return err
		}
	}
	list, err := copies(to)
	if err != nil {
		return err
	}
	if makeOne && len(list) > keep {
		for _, c := range list[keep:] {
			err = errors.Join(err, os.Remove(filepath.Join(to, c.Name)))
		}
		list = list[:keep]
	}
	return errors.Join(err, json.NewEncoder(out).Encode(list))
}

func copies(dir string) ([]core.ClusterCopy, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []core.ClusterCopy{}
	for _, f := range files {
		m := named.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		at, err := time.Parse(layout, m[1])
		info, ierr := f.Info()
		if err == nil && ierr == nil {
			out = append(out, core.ClusterCopy{Name: f.Name(), At: at, Size: info.Size()})
		}
	}
	slices.SortFunc(out, func(a, b core.ClusterCopy) int { return cmp.Compare(b.Name, a.Name) })
	return out, nil
}

// save écrit l'archive à côté, puis la met en place : une copie interrompue ne
// passe jamais pour une bonne.
func save(from, file string) (err error) {
	tmp := file + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	zip := gzip.NewWriter(f)
	out := tar.NewWriter(zip)
	found := false
	err = filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			// Swarm remplace ses journaux en marche : un fichier peut disparaître.
			if errors.Is(err, fs.ErrNotExist) && name != from {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			return err
		}
		head, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, name)
		if err != nil {
			return err
		}
		head.Name = filepath.Join("swarm", rel)
		if info.IsDir() {
			head.Name += "/"
			return out.WriteHeader(head)
		}
		src, err := os.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer src.Close()
		if err := out.WriteHeader(head); err != nil {
			return err
		}
		found = true
		// Un journal grandit pendant la lecture : s'en tenir à la taille annoncée.
		_, err = io.CopyN(out, src, head.Size)
		return err
	})
	if err == nil && !found {
		err = errors.New("l'état de Swarm est vide")
	}
	if err = errors.Join(err, out.Close(), zip.Close(), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}
