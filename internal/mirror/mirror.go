// Package mirror recopie un dossier à l'identique. Il tourne dans un conteneur
// jetable, sans réseau, qui ne voit que la source et la destination.
package mirror

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	From = "/from"
	To   = "/to"
	// Le disque du serveur ne doit jamais se remplir à cause d'une copie.
	// Un dixième lui reste, ou 5 Gio sur un grand disque.
	share = 10
	most  = 5 << 30
	every = 500 * time.Millisecond
)

// Size décrit une source avant sa copie.
type Size struct {
	Bytes int64 `json:"bytes"`
	File  bool  `json:"file"` // un fichier seul, pas un dossier
	Free  int64 `json:"free"` // place que la copie peut prendre sur ce disque
}

// Event est une ligne de progression. Error n'est rempli que sur la dernière.
type Event struct {
	Percent int    `json:"percent"`
	Done    bool   `json:"done"`
	Error   string `json:"error,omitempty"`
}

// Serve exécute « measure » ou « copy ».
func Serve(args []string, out io.Writer) error {
	enc := json.NewEncoder(out)
	switch {
	case len(args) == 1 && args[0] == "copy":
		last, at := -1, time.Time{}
		err := Copy(From, To, func(percent int) {
			if percent != last && time.Since(at) > every {
				last, at = percent, time.Now()
				_ = enc.Encode(Event{Percent: percent})
			}
		})
		end := Event{Percent: 100, Done: true}
		if err != nil {
			end.Error = err.Error()
		}
		return enc.Encode(end)
	case len(args) == 2 && args[0] == "measure":
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		list := []Size{}
		for i := range n {
			s, err := Measure(filepath.Join(From, strconv.Itoa(i)))
			if err != nil {
				return err
			}
			list = append(list, s)
		}
		return enc.Encode(list)
	}
	return errors.New("indiquez « copy » ou « measure »")
}

// Measure additionne la place réelle d'un dossier.
func Measure(root string) (Size, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return Size{}, err
	}
	out := Size{File: !info.IsDir()}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(root, &disk); err != nil {
		return out, err
	}
	out.Free = max(0, int64(disk.Bavail)*disk.Bsize-min(int64(disk.Blocks)*disk.Bsize/share, most))
	if !out.File {
		out.Bytes = sizeOf(root)
	}
	return out, nil
}

func sizeOf(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // disparu entre-temps
		}
		if info, err := d.Info(); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}
		return nil
	})
	return total
}

type inode struct{ dev, ino uint64 }

type copier struct {
	from, to    string
	links       map[inode]string // premier nom d'un fichier qui en a plusieurs
	done, total int64
	tell        func(int)
}

// Copy rend to identique à from. Relancée, elle ne recopie que ce qui diffère
// et retire ce qui n'est plus dans la source.
func Copy(from, to string, tell func(percent int)) error {
	c := copier{from: from, to: to, links: map[inode]string{}, total: max(1, sizeOf(from)), tell: tell}
	return c.dir(".")
}

func (c *copier) dir(rel string) error {
	src, dst := filepath.Join(c.from, rel), filepath.Join(c.to, rel)
	list, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, e := range list {
		keep[e.Name()] = true
	}
	there, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	for _, e := range there {
		if !keep[e.Name()] {
			if err := os.RemoveAll(filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, e := range list {
		err := c.one(filepath.Join(rel, e.Name()))
		// Un service en marche efface des fichiers pendant la copie.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s : %w", filepath.Join(rel, e.Name()), err)
		}
	}
	// En dernier : remplir un dossier change sa date.
	st, err := stat(src)
	if err != nil {
		return err
	}
	return dress(src, dst, st)
}

func stat(name string) (*syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(name, &st); err != nil {
		return nil, &fs.PathError{Op: "lire", Path: name, Err: err}
	}
	return &st, nil
}

func (c *copier) one(rel string) error {
	src, dst := filepath.Join(c.from, rel), filepath.Join(c.to, rel)
	st, err := stat(src)
	if err != nil {
		return err
	}
	old, err := stat(dst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	kind := st.Mode & syscall.S_IFMT
	if kind == syscall.S_IFDIR {
		if old != nil && old.Mode&syscall.S_IFMT != kind {
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
			old = nil
		}
		if old == nil {
			if err := os.Mkdir(dst, 0o700); err != nil {
				return err
			}
		}
		return c.dir(rel)
	}
	c.done += st.Blocks * 512
	defer func() { c.tell(int(min(99, c.done*100/c.total))) }()
	id := inode{uint64(st.Dev), st.Ino}
	if first := c.links[id]; first != "" {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
		return os.Link(filepath.Join(c.to, first), dst)
	}
	if st.Nlink > 1 {
		c.links[id] = rel
	}
	// Un fichier de même taille et de même date, à la nanoseconde, n'a pas bougé.
	// Un nom multiple est refait : l'ancien pouvait mener à un autre fichier.
	if kind == syscall.S_IFREG && old != nil && old.Mode&syscall.S_IFMT == kind && st.Nlink == 1 && old.Nlink == 1 && old.Size == st.Size && old.Mtim == st.Mtim {
		return dress(src, dst, st)
	}
	if old != nil {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	switch kind {
	case syscall.S_IFREG:
		if err := data(src, dst, st.Size); err != nil {
			return err
		}
	case syscall.S_IFLNK:
		to, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(to, dst); err != nil {
			return err
		}
	case syscall.S_IFSOCK:
		return nil // le service le recrée en démarrant
	default:
		if err := syscall.Mknod(dst, st.Mode, int(st.Rdev)); err != nil {
			return err
		}
	}
	return dress(src, dst, st)
}

// data recopie le contenu en gardant ses trous : une base peut annoncer un
// fichier bien plus grand que la place qu'il occupe.
func data(src, dst string, size int64) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	for at := int64(0); at < size; {
		start, serr := unix.Seek(int(in.Fd()), at, unix.SEEK_DATA)
		if errors.Is(serr, unix.ENXIO) {
			break // plus que du vide
		}
		end := size
		if serr != nil {
			start = at // ce disque ne sait pas montrer les trous
		} else if e, eerr := unix.Seek(int(in.Fd()), start, unix.SEEK_HOLE); eerr == nil {
			end = e
		}
		if _, err := in.Seek(start, io.SeekStart); err != nil {
			return err
		}
		if _, err := out.Seek(start, io.SeekStart); err != nil {
			return err
		}
		n, err := io.CopyN(out, in, end-start)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if n == 0 {
			break // raccourci pendant la lecture
		}
		at = start + n
	}
	return out.Truncate(size)
}

// dress donne à la copie le propriétaire, les droits, les attributs et la date.
func dress(src, dst string, st *syscall.Stat_t) error {
	if err := os.Lchown(dst, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFLNK {
		// Après le propriétaire : le changer efface le bit setuid.
		if err := syscall.Chmod(dst, st.Mode&0o7777); err != nil {
			return err
		}
		attributes(src, dst)
	}
	times := []unix.Timespec{{Sec: st.Atim.Sec, Nsec: st.Atim.Nsec}, {Sec: st.Mtim.Sec, Nsec: st.Mtim.Nsec}}
	return unix.UtimesNanoAt(unix.AT_FDCWD, dst, times, unix.AT_SYMLINK_NOFOLLOW)
}

// attributes recopie les attributs étendus. Un disque qui n'en a pas n'empêche
// pas la copie.
func attributes(src, dst string) {
	n, err := unix.Llistxattr(src, nil)
	if err != nil || n == 0 {
		return
	}
	names := make([]byte, n)
	if n, err = unix.Llistxattr(src, names); err != nil {
		return
	}
	for start, i := 0, 0; i < n; i++ {
		if names[i] != 0 {
			continue
		}
		name := string(names[start:i])
		start = i + 1
		size, err := unix.Lgetxattr(src, name, nil)
		if err != nil {
			continue
		}
		value := make([]byte, size)
		if size, err = unix.Lgetxattr(src, name, value); err == nil {
			_ = unix.Lsetxattr(dst, name, value[:size], 0)
		}
	}
}
