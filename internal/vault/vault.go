// Package vault copie et restaure des volumes avec restic. Il tourne dans un
// conteneur à part, sans réseau, qui ne voit que les volumes concernés et le
// dossier de sauvegarde. Il parle à l'agent par son entrée et sa sortie.
package vault

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	Repo   = "/repo"
	Source = "/source"
	restic = "/restic"

	OpBackup  = "backup"
	OpRestore = "restore"
	OpTidy    = "tidy"
	OpList    = "list"

	EventProgress = "progress"
	EventFreeze   = "freeze" // les services peuvent être figés, une ligne est attendue
	EventDone     = "done"

	tagVolume = "volume="
	tagBefore = "avant-restauration"
	// Le disque du serveur ne doit jamais se remplir à cause d'une copie.
	reserve = 10 // pour cent
)

type Order struct {
	Op       string
	Password string
	Node     string
	Volume   string
	Snapshot string
	Freeze   bool // copier une seconde fois, services figés
	Before   bool
	Keep     int
	Verify   bool
	Drop     []string // copies à supprimer
}

type Event struct {
	Event   string
	Percent int        `json:",omitempty"`
	ID      string     `json:",omitempty"` // copie faite
	Partial bool       `json:",omitempty"` // des fichiers ont changé pendant la copie
	Vault   core.Vault `json:",omitzero"`
	Error   string     `json:",omitempty"`
}

type worker struct {
	Order
	in  *bufio.Reader
	out *json.Encoder
}

// Serve exécute une demande.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	w := worker{in: bufio.NewReader(in), out: json.NewEncoder(out)}
	line, err := w.in.ReadBytes('\n')
	if err != nil {
		return err
	}
	if err := json.Unmarshal(line, &w.Order); err != nil {
		return errors.New("demande illisible")
	}
	done, err := w.run(ctx)
	done.Event = EventDone
	if err != nil {
		done.Error = err.Error()
	}
	return w.out.Encode(done)
}

func (w *worker) run(ctx context.Context) (Event, error) {
	var out Event
	if w.Volume != "" && !core.VolumeName.MatchString(w.Volume) {
		return out, errors.New("nom de volume refusé")
	}
	exists, err := w.open(ctx)
	if err != nil {
		return out, err
	}
	if !exists {
		if w.Op != OpBackup {
			out.Vault.Snapshots = []core.Snapshot{}
			return out, nil
		}
		if err := os.Chmod(Repo, 0o700); err != nil {
			return out, err
		}
		if _, err := w.restic(ctx, "init"); err != nil {
			return out, err
		}
	}
	// L'agent ne lance qu'une tâche à la fois : un verrou présent est un reste.
	if w.Op != OpList {
		if _, err := w.restic(ctx, "unlock", "--remove-all"); err != nil {
			return out, err
		}
	}
	switch w.Op {
	case OpBackup:
		out.ID, out.Partial, err = w.backup(ctx)
		return out, err
	case OpRestore:
		return out, w.restore(ctx)
	case OpTidy:
		err = w.tidy(ctx)
	}
	v, lerr := w.list(ctx)
	out.Vault = v
	return out, errors.Join(err, lerr)
}

// open dit si le dossier contient déjà des copies lisibles avec cette clé.
func (w *worker) open(ctx context.Context) (bool, error) {
	if _, err := os.Stat(filepath.Join(Repo, "config")); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	_, err := w.restic(ctx, "cat", "config", "--no-lock")
	return true, err
}

func (w *worker) backup(ctx context.Context) (id string, partial bool, err error) {
	path := filepath.Join(Source, w.Volume)
	if err := w.room(ctx, path); err != nil {
		return "", false, err
	}
	args := []string{"backup", path, "--host", w.Node, "--tag", tagVolume + w.Volume}
	if w.Before {
		args = append(args, "--tag", tagBefore)
	}
	first, partial, err := w.copy(ctx, args)
	if err != nil || !w.Freeze {
		return first, partial, err
	}
	// Presque tout est copié. La seconde passe ne lit que ce qui a changé, le
	// temps d'un court arrêt sur image : la copie est alors cohérente.
	if err := w.out.Encode(Event{Event: EventFreeze}); err != nil {
		return "", false, err
	}
	if _, err := w.in.ReadBytes('\n'); err != nil {
		return "", false, err
	}
	second, partial, err := w.copy(ctx, args)
	if err != nil {
		return "", false, err
	}
	if first != second {
		_, err = w.restic(ctx, "forget", first)
	}
	return second, partial, err
}

// room vérifie que la première copie d'un volume tient sur le disque.
func (w *worker) room(ctx context.Context, path string) error {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(Repo, &disk); err != nil {
		return err
	}
	free, total := int64(disk.Bavail)*disk.Bsize, int64(disk.Blocks)*disk.Bsize
	need := int64(0)
	v, err := w.list(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(v.Snapshots, func(s core.Snapshot) bool { return s.Volume == w.Volume }) {
		need = sizeOf(path)
	}
	if free-need < total*reserve/100 {
		return fmt.Errorf("il ne resterait pas assez de place sur le disque : %d Mio libres, %d Mio à copier", free>>20, need>>20)
	}
	return nil
}

func (w *worker) copy(ctx context.Context, args []string) (id string, partial bool, err error) {
	last := -1
	err = w.stream(ctx, args, func(line []byte) {
		var m struct {
			Type    string  `json:"message_type"`
			Percent float64 `json:"percent_done"`
			ID      string  `json:"snapshot_id"`
		}
		if json.Unmarshal(line, &m) != nil {
			return
		}
		if m.Type == "summary" {
			id = m.ID
		}
		if p := int(m.Percent * 100); m.Type == "status" && p > last {
			last = p
			_ = w.out.Encode(Event{Event: EventProgress, Percent: p})
		}
	})
	// Code 3 : la copie existe, mais des fichiers n'ont pas pu être lus.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 && id != "" {
		return id, true, nil
	}
	if err == nil && id == "" {
		err = errors.New("restic n'a pas confirmé la copie")
	}
	return id, false, err
}

func (w *worker) restore(ctx context.Context) error {
	v, err := w.list(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(v.Snapshots, func(s core.Snapshot) bool { return s.ID == w.Snapshot && s.Volume == w.Volume }) {
		return errors.New("cette copie n'existe plus")
	}
	last := -1
	// Partir du dossier parent rend aussi au volume son propriétaire et ses
	// droits. Partir de la racine échouerait : elle est en lecture seule.
	return w.stream(ctx, []string{"restore", w.Snapshot + ":" + Source, "--target", Source, "--include", "/" + w.Volume, "--delete"}, func(line []byte) {
		var m struct {
			Type    string  `json:"message_type"`
			Percent float64 `json:"percent_done"`
		}
		if json.Unmarshal(line, &m) == nil && m.Type == "status" && int(m.Percent*100) > last {
			last = int(m.Percent * 100)
			_ = w.out.Encode(Event{Event: EventProgress, Percent: last})
		}
	})
}

func (w *worker) tidy(ctx context.Context) error {
	var err error
	if len(w.Drop) > 0 {
		_, err = w.restic(ctx, append([]string{"forget", "--prune"}, w.Drop...)...)
	}
	if err == nil && w.Keep > 0 {
		_, err = w.restic(ctx, "forget", "--group-by", "paths", "--keep-within", "2d", "--keep-daily", strconv.Itoa(w.Keep), "--keep-weekly", "4", "--keep-monthly", "6", "--prune")
	}
	if err == nil && w.Verify {
		_, err = w.restic(ctx, "check", "--read-data-subset", "5%")
	}
	return err
}

func (w *worker) list(ctx context.Context) (core.Vault, error) {
	out := core.Vault{Snapshots: []core.Snapshot{}}
	raw, err := w.restic(ctx, "snapshots", "--json", "--no-lock")
	if err != nil {
		return out, err
	}
	out.Snapshots, err = parse(raw)
	out.Size = sizeOf(Repo)
	return out, err
}

func parse(raw []byte) ([]core.Snapshot, error) {
	out := []core.Snapshot{}
	var list []struct {
		ID      string    `json:"id"`
		At      time.Time `json:"time"`
		Tags    []string  `json:"tags"`
		Summary struct {
			Size int64 `json:"total_bytes_processed"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return out, fmt.Errorf("liste des copies illisible : %w", err)
	}
	for _, s := range list {
		x := core.Snapshot{ID: s.ID, At: s.At, Size: s.Summary.Size, Before: slices.Contains(s.Tags, tagBefore)}
		for _, t := range s.Tags {
			if name, ok := strings.CutPrefix(t, tagVolume); ok {
				x.Volume = name
			}
		}
		if x.Volume != "" {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(a, b core.Snapshot) int { return b.At.Compare(a.At) })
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

func (w *worker) command(ctx context.Context, args []string) *exec.Cmd {
	c := exec.CommandContext(ctx, restic, append([]string{"--repo", Repo, "--no-cache"}, args...)...)
	// La clé passe par l'environnement du processus, jamais par ses arguments.
	c.Env = []string{"RESTIC_PASSWORD=" + w.Password, "RESTIC_PROGRESS_FPS=1", "HOME=/", "GOGC=30"}
	return c
}

func (w *worker) restic(ctx context.Context, args ...string) ([]byte, error) {
	c := w.command(ctx, args)
	var out, problem bytes.Buffer
	c.Stdout, c.Stderr = &out, &problem
	if err := c.Run(); err != nil {
		return nil, explain(err, problem.String())
	}
	return out.Bytes(), nil
}

func (w *worker) stream(ctx context.Context, args []string, each func([]byte)) error {
	c := w.command(ctx, append(args, "--json"))
	var problem bytes.Buffer
	c.Stderr = &problem
	pipe, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(pipe)
	lines.Buffer(nil, 4<<20)
	for lines.Scan() {
		each(lines.Bytes())
	}
	_, _ = io.Copy(io.Discard, pipe)
	return explain(c.Wait(), problem.String())
}

// explain garde le code de sortie et ajoute la dernière raison de restic.
func explain(err error, problem string) error {
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 12 {
		return errors.New("la clé des sauvegardes n'ouvre pas ce dossier")
	}
	if strings.Contains(problem, "no space left") {
		return errors.New("le disque du serveur est plein")
	}
	return fmt.Errorf("restic : %.300s (%w)", reasonIn(problem), err)
}

// reasonIn cherche l'explication utile. Avec --json, restic écrit une ligne par
// fichier en erreur, puis un résumé qui ne dit que leur nombre.
func reasonIn(problem string) string {
	lines := strings.Split(strings.TrimSpace(problem), "\n")
	for _, line := range lines {
		var m struct {
			Type  string `json:"message_type"`
			Item  string `json:"item"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Type == "error" && m.Error.Message != "" {
			return strings.TrimSpace(m.Error.Message + " " + m.Item)
		}
	}
	last := lines[len(lines)-1]
	var end struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(last), &end) == nil && end.Message != "" {
		return strings.TrimPrefix(end.Message, "Fatal: ")
	}
	return last
}
