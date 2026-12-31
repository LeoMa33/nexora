package swarm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/vault"
)

const (
	// VaultDir contient les copies chiffrées des volumes.
	VaultDir  = SaveDir + "/volumes"
	labelRole = "nexora.role"
	roleVault = "vault"

	// Un service figé trop longtemps se verrait : mieux vaut une copie prise
	// pendant qu'il travaille.
	freezeLimit = 20 * time.Second
	volumeLimit = 12 * time.Hour
	stopLimit   = 90 * time.Second
)

var (
	_ core.VaultKeeper = (*Reader)(nil)

	errVaultBusy = core.Refusal("Une sauvegarde ou une restauration est déjà en cours sur ce serveur.")
)

// vaultWork suit la seule tâche de sauvegarde en cours sur ce serveur.
type vaultWork struct {
	mu     sync.Mutex
	status core.VaultStatus
	stop   context.CancelFunc
	wait   sync.WaitGroup
}

func (r *Reader) VaultStatus(context.Context) (core.VaultStatus, error) {
	r.vault.mu.Lock()
	defer r.vault.mu.Unlock()
	s := r.vault.status
	s.Done, s.Failed, s.Notes = append([]string{}, s.Done...), append([]core.VaultFault{}, s.Failed...), append([]core.VaultFault{}, s.Notes...)
	return s, nil
}

func (r *Reader) vaultSet(change func(*core.VaultStatus)) {
	r.vault.mu.Lock()
	defer r.vault.mu.Unlock()
	change(&r.vault.status)
}

func (r *Reader) vaultStart(run func(context.Context)) (int64, error) {
	r.vault.mu.Lock()
	defer r.vault.mu.Unlock()
	if r.vault.status.Busy {
		return 0, errVaultBusy
	}
	ctx, stop := context.WithCancel(context.Background())
	job := time.Now().UnixMilli()
	r.vault.status, r.vault.stop = core.VaultStatus{Job: job, Busy: true}, stop
	r.vault.wait.Go(func() {
		defer stop()
		run(ctx)
		r.vaultSet(func(s *core.VaultStatus) { s.Busy, s.Volume, s.Step, s.Percent = false, "", "", 0 })
	})
	return job, nil
}

// Settle interrompt la tâche en cours et attend que les services figés aient
// repris. L'agent l'appelle avant de s'arrêter.
func (r *Reader) Settle() {
	r.vault.mu.Lock()
	if r.vault.stop != nil {
		r.vault.stop()
	}
	r.vault.mu.Unlock()
	r.settleRaise()
	done := make(chan struct{})
	go func() { r.vault.wait.Wait(); r.raise.wait.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
	}
}

// Mend répare ce qu'un arrêt brutal de l'agent a pu laisser : un conteneur de
// sauvegarde orphelin et les services qu'il gardait figés.
func (r *Reader) Mend(ctx context.Context) {
	r.renewHost(ctx)
	r.readCuts(ctx)
	r.renewSensor(ctx)
	r.renewLocals(ctx)
	r.mendSweep(ctx)
	r.mendRaise(ctx)
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelRole+"="+roleVault)})
	if err != nil {
		slog.Error("chercher une sauvegarde interrompue", "erreur", err)
		return
	}
	for _, c := range list.Items {
		if _, err := r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			slog.Error("retirer une sauvegarde interrompue", "erreur", err)
		}
		for _, m := range c.Mounts {
			if m.Name == "" {
				continue
			}
			users, err := r.usersOf(ctx, m.Name)
			if err != nil {
				slog.Error("réveiller les services figés", "volume", m.Name, "erreur", err)
			}
			for _, u := range users {
				if u.State == container.StatePaused {
					r.unpause(ctx, u.ID)
				}
			}
		}
	}
}

// usersOf liste les conteneurs en marche ou figés qui utilisent un volume.
func (r *Reader) usersOf(ctx context.Context, volume string) ([]container.Summary, error) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("volume", volume)})
	if err != nil {
		return nil, err
	}
	// Le filtre de Docker accepte aussi un chemin : seul le nom exact compte.
	return slices.DeleteFunc(list.Items, func(c container.Summary) bool {
		return c.Labels[labelRole] == roleVault || !slices.ContainsFunc(c.Mounts, func(m container.MountPoint) bool { return m.Name == volume })
	}), nil
}

func (r *Reader) unpause(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := r.docker.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{}); err != nil && !errdefs.IsNotFound(err) {
		slog.Error("réveiller un service figé", "conteneur", id, "erreur", err)
	}
}

// freeze fige les conteneurs d'un volume. Un reverse proxy ne l'est jamais :
// tous les domaines s'arrêteraient de répondre avec lui.
func (r *Reader) freeze(ctx context.Context, volume string) (thaw func(), err error) {
	users, err := r.usersOf(ctx, volume)
	if err != nil {
		return func() {}, err
	}
	var held []string
	for _, c := range users {
		if c.State != container.StateRunning || proxyImage.MatchString(c.Image) {
			continue
		}
		if _, perr := r.docker.ContainerPause(ctx, c.ID, client.ContainerPauseOptions{}); perr != nil {
			err = errors.Join(err, perr)
			continue
		}
		held = append(held, c.ID)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, id := range held {
				r.unpause(ctx, id)
			}
		})
	}, err
}

// localVolume contrôle qu'un volume existe et peut être copié d'ici.
func (r *Reader) localVolume(ctx context.Context, name string) (exists bool, err error) {
	v, err := r.docker.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	switch {
	case errdefs.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, err
	case isOwn(v.Volume.Name, v.Volume.Labels):
		return true, errOwn
	case v.Volume.Driver != "local":
		return true, core.Refusal("Ce volume est géré par une extension de Docker, Nexora ne sait pas le copier.")
	}
	return true, nil
}

func (r *Reader) Vault(ctx context.Context, password string) (core.Vault, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	done, err := r.vaultRun(ctx, vault.Order{Op: vault.OpList, Password: password}, nil)
	return done.Vault, err
}

func (r *Reader) Backup(_ context.Context, o core.VaultOrder) (int64, error) {
	if err := o.Check(); err != nil {
		return 0, err
	}
	return r.vaultStart(func(ctx context.Context) {
		for _, name := range o.Volumes {
			r.vaultSet(func(s *core.VaultStatus) { s.Volume, s.Step, s.Percent = name, "Copie", 0 })
			note, err := r.backupVolume(ctx, name, o.Password)
			r.vaultSet(func(s *core.VaultStatus) {
				if err != nil {
					slog.Error("sauvegarder un volume", "volume", name, "erreur", err)
					s.Failed = append(s.Failed, core.VaultFault{Volume: name, Reason: reasonOf(err)})
					return
				}
				s.Done = append(s.Done, name)
				if note != "" {
					s.Notes = append(s.Notes, core.VaultFault{Volume: name, Reason: note})
				}
			})
			if ctx.Err() != nil {
				return
			}
		}
		if o.Keep == 0 && !o.Verify && len(o.Drop) == 0 {
			return
		}
		r.vaultSet(func(s *core.VaultStatus) { s.Volume, s.Step, s.Percent = "", "Rangement", 0 })
		if _, err := r.vaultRun(ctx, vault.Order{Op: vault.OpTidy, Password: o.Password, Keep: o.Keep, Verify: o.Verify, Drop: o.Drop}, nil); err != nil {
			slog.Error("ranger les sauvegardes", "erreur", err)
			r.vaultSet(func(s *core.VaultStatus) { s.Failed = append(s.Failed, core.VaultFault{Reason: reasonOf(err)}) })
		}
	})
}

func reasonOf(err error) string {
	if errors.Is(err, context.Canceled) {
		return "La sauvegarde a été interrompue par l'arrêt de l'agent."
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "La copie a dépassé 12 heures."
	}
	return err.Error()
}

func (r *Reader) backupVolume(ctx context.Context, name, password string) (note string, err error) {
	ctx, cancel := context.WithTimeout(ctx, volumeLimit)
	defer cancel()
	exists, err := r.localVolume(ctx, name)
	if err == nil && !exists {
		err = core.Refusal("Ce volume n'existe plus.")
	}
	if err != nil {
		return "", err
	}
	users, err := r.usersOf(ctx, name)
	if err != nil {
		return "", err
	}
	thaw, late := func() {}, false
	var mu sync.Mutex // garde late
	defer func() { thaw() }()
	order := vault.Order{Op: vault.OpBackup, Password: password, Volume: name, Freeze: len(users) > 0}
	done, err := r.vaultRun(ctx, order, func() {
		r.vaultSet(func(s *core.VaultStatus) { s.Step, s.Percent = "Derniers changements", 0 })
		release, ferr := r.freeze(ctx, name)
		if ferr != nil {
			slog.Warn("figer un service", "volume", name, "erreur", ferr)
			mu.Lock()
			late = true
			mu.Unlock()
		}
		timer := time.AfterFunc(freezeLimit, func() {
			mu.Lock()
			late = true
			mu.Unlock()
			release()
		})
		thaw = func() { timer.Stop(); release() }
	})
	if err != nil {
		return "", err
	}
	mu.Lock()
	defer mu.Unlock()
	switch {
	case done.Partial:
		return "Certains fichiers n'ont pas pu être lus.", nil
	case late:
		return "Le service travaillait pendant la copie : ses tout derniers changements peuvent être incomplets.", nil
	}
	return "", nil
}

// RestoreVolume remet un volume dans l'état d'une copie. Il garde d'abord une
// copie de l'état actuel, et y revient si la restauration échoue.
func (r *Reader) RestoreVolume(ctx context.Context, o core.RestoreVolume) (int64, error) {
	if err := o.Check(); err != nil {
		return 0, err
	}
	if _, err := r.localVolume(ctx, o.Volume); err != nil {
		return 0, err
	}
	return r.vaultStart(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, volumeLimit)
		defer cancel()
		broken, err := r.restoreVolume(ctx, o)
		r.vaultSet(func(s *core.VaultStatus) {
			s.Broken = broken
			if err != nil {
				slog.Error("restaurer un volume", "volume", o.Volume, "erreur", err)
				s.Failed = append(s.Failed, core.VaultFault{Volume: o.Volume, Reason: reasonOf(err)})
			} else {
				s.Done = append(s.Done, o.Volume)
			}
		})
	})
}

func (r *Reader) restoreVolume(ctx context.Context, o core.RestoreVolume) (broken bool, err error) {
	step := func(name string) {
		r.vaultSet(func(s *core.VaultStatus) { s.Volume, s.Step, s.Percent = o.Volume, name, 0 })
	}
	step("Arrêt des services")
	if err := r.freed(ctx, o.Volume); err != nil {
		return false, err
	}
	exists, err := r.localVolume(ctx, o.Volume)
	if err != nil {
		return false, err
	}
	before := ""
	if exists {
		step("Copie de l'état actuel")
		done, err := r.vaultRun(ctx, vault.Order{Op: vault.OpBackup, Password: o.Password, Volume: o.Volume, Before: true}, nil)
		if err == nil && done.Partial {
			err = errors.New("certains fichiers n'ont pas pu être lus")
		}
		if err != nil {
			return false, fmt.Errorf("L'état actuel n'a pas pu être copié, rien n'a été restauré : %w", err)
		}
		before = done.ID
	} else if _, err := r.docker.VolumeCreate(ctx, client.VolumeCreateOptions{Name: o.Volume, Labels: map[string]string{labelManaged: "true"}}); err != nil {
		return false, err
	}
	// Un service a pu redémarrer pendant la copie.
	if err := r.freed(ctx, o.Volume); err != nil {
		return false, err
	}
	step("Restauration")
	_, err = r.vaultRun(ctx, vault.Order{Op: vault.OpRestore, Password: o.Password, Volume: o.Volume, Snapshot: o.Snapshot}, nil)
	if err == nil {
		return false, nil
	}
	if before == "" {
		return true, fmt.Errorf("La restauration a échoué : %w", err)
	}
	step("Retour à l'état précédent")
	if _, berr := r.vaultRun(ctx, vault.Order{Op: vault.OpRestore, Password: o.Password, Volume: o.Volume, Snapshot: before}, nil); berr != nil {
		return true, fmt.Errorf("La restauration a échoué : %w. Le retour à l'état précédent a échoué aussi : %w", err, berr)
	}
	return false, fmt.Errorf("La restauration a échoué, le volume est revenu à son état précédent : %w", err)
}

// freed attend que plus aucun conteneur n'utilise le volume.
func (r *Reader) freed(ctx context.Context, volume string) error {
	for end := time.Now().Add(stopLimit); ; {
		users, err := r.usersOf(ctx, volume)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			return nil
		}
		if time.Now().After(end) {
			names := []string{}
			for _, c := range users {
				names = append(names, strings.TrimPrefix(strings.Join(c.Names, " "), "/"))
			}
			return fmt.Errorf("Ce volume est encore utilisé par %s, rien n'a été restauré.", strings.Join(names, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// vaultRun lance un conteneur jetable qui fait le travail : l'agent ne monte
// ainsi ni les volumes ni le dossier de sauvegarde.
func (r *Reader) vaultRun(ctx context.Context, o vault.Order, freeze func()) (vault.Event, error) {
	var none vault.Event
	image, err := r.ownImage(ctx)
	if err != nil {
		return none, err
	}
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return none, err
	}
	o.Node = info.Info.Name
	binds := []string{VaultDir + ":" + vault.Repo}
	// Lire tous les fichiers, quels que soient leurs droits.
	caps := []string{"DAC_READ_SEARCH", "DAC_OVERRIDE"}
	switch o.Op {
	case vault.OpBackup:
		binds = append(binds, o.Volume+":"+vault.Source+"/"+o.Volume+":ro,nocopy")
	case vault.OpRestore:
		binds = append(binds, o.Volume+":"+vault.Source+"/"+o.Volume+":rw,nocopy")
		caps = append(caps, "CHOWN", "FOWNER", "FSETID", "MKNOD", "SETFCAP")
	}
	pids := int64(200)
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: image, Cmd: []string{"vault"}, User: "0:0",
			OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
			Labels: map[string]string{labelStack: ownStack, labelRole: roleVault},
		},
		HostConfig: &container.HostConfig{
			Binds: binds, NetworkMode: "none", ReadonlyRootfs: true,
			CapDrop: []string{"ALL"}, CapAdd: caps, SecurityOpt: []string{"no-new-privileges"},
			Tmpfs:     map[string]string{"/tmp": "size=256m,mode=0700"},
			LogConfig: container.LogConfig{Type: "none"},
			// Vos services passent avant la sauvegarde.
			Resources: container.Resources{Memory: 768 << 20, PidsLimit: &pids, CPUShares: 128},
		},
	})
	if err != nil {
		return none, fmt.Errorf("préparer la sauvegarde : %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if _, err := r.docker.ContainerRemove(ctx, made.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Warn("retirer le conteneur de sauvegarde", "erreur", err)
		}
	}()
	link, err := r.docker.ContainerAttach(ctx, made.ID, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return none, err
	}
	defer link.Close()
	stop := context.AfterFunc(ctx, link.Close)
	defer stop()
	if _, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		return none, err
	}
	if err := json.NewEncoder(link.Conn).Encode(o); err != nil {
		return none, err
	}
	out, in := io.Pipe()
	defer out.Close()
	var problems strings.Builder
	go func() {
		_, err := stdcopy.StdCopy(in, &problems, link.Reader)
		in.CloseWithError(err)
	}()
	for lines := bufio.NewReader(out); ; {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			if ctx.Err() != nil {
				return none, ctx.Err()
			}
			return none, fmt.Errorf("la sauvegarde s'est arrêtée sans réponse (%.300s)", strings.TrimSpace(problems.String()))
		}
		var e vault.Event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Event {
		case vault.EventProgress:
			r.vaultSet(func(s *core.VaultStatus) {
				if s.Busy {
					s.Percent = e.Percent
				}
			})
		case vault.EventFreeze:
			if freeze != nil {
				freeze()
			}
			if _, err := link.Conn.Write([]byte("\n")); err != nil {
				return none, err
			}
		case vault.EventDone:
			if e.Error != "" {
				return e, errors.New(e.Error)
			}
			return e, nil
		}
	}
}
