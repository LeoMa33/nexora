package swarm

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/tidy"
)

// SaveDir est le dossier du serveur où Nexora garde ses copies.
const SaveDir = "/var/lib/nexora/save"

// disk lit et écrit dans un dossier du serveur. Il passe par un conteneur
// jamais démarré : l'agent n'a ainsi aucun dossier du serveur monté, et Docker
// crée le dossier s'il manque, sur n'importe quel serveur du cluster.
type disk interface {
	read(ctx context.Context, name string) ([]byte, error) // nil si absent
	write(ctx context.Context, files map[string][]byte) error
	// scrub efface un service des fichiers de sa stack, anciennes versions comprises.
	scrub(ctx context.Context, stack, service string) error
}

type hostDisk struct{ r *Reader }

func (d hostDisk) open(ctx context.Context) (string, func(), error) {
	image, err := d.r.ownImage(ctx)
	if err != nil {
		return "", nil, err
	}
	made, err := d.r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: image, Cmd: []string{"version"}, Labels: map[string]string{labelStack: ownStack}},
		HostConfig: &container.HostConfig{Binds: []string{SaveDir + ":/save"}, NetworkMode: "none"},
	})
	if err != nil {
		return "", nil, fmt.Errorf("ouvrir %s : %w", SaveDir, err)
	}
	return made.ID, func() {
		if _, err := d.r.docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Warn("retirer le conteneur de copie", "erreur", err)
		}
	}, nil
}

func (d hostDisk) read(ctx context.Context, name string) ([]byte, error) {
	id, done, err := d.open(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	res, err := d.r.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: path.Join("/save", name)})
	if errdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer res.Content.Close()
	files := tar.NewReader(res.Content)
	if _, err := files.Next(); err != nil {
		return nil, err
	}
	return io.ReadAll(files)
}

func (d hostDisk) write(ctx context.Context, files map[string][]byte) error {
	id, done, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer done()
	var buf bytes.Buffer
	out, now := tar.NewWriter(&buf), time.Now()
	dirs := []string{}
	for name, data := range files {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
		}
		err = errors.Join(err, out.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: now}))
		_, werr := out.Write(data)
		err = errors.Join(err, werr)
	}
	// Les dossiers en dernier, pour que leurs droits s'appliquent sûrement.
	for _, dir := range append(dirs, ".") {
		err = errors.Join(err, out.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o700, ModTime: now}))
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	_, err = d.r.docker.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/save", Content: &buf, AllowOverwriteDirWithFile: false})
	return err
}

// scrub passe par un conteneur : l'agent n'a pas accès aux fichiers du serveur.
func (d hostDisk) scrub(ctx context.Context, stack, service string) error {
	if _, err := d.r.once(ctx, []string{SaveDir + "/stacks:" + tidy.Dir}, "tidy", stack, service); err != nil {
		return fmt.Errorf("réécrire les fichiers de %s : %w", SaveDir, err)
	}
	return nil
}

// once lance une commande de Nexora dans un conteneur jetable, qui ne voit que
// les dossiers donnés, et renvoie ce qu'elle écrit.
func (r *Reader) once(ctx context.Context, binds []string, args ...string) ([]byte, error) {
	image, err := r.ownImage(ctx)
	if err != nil {
		return nil, err
	}
	made, err := r.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: image, Cmd: args, User: "0:0", Labels: map[string]string{labelStack: ownStack}},
		HostConfig: &container.HostConfig{
			Binds: binds, NetworkMode: "none", ReadonlyRootfs: true,
			CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"},
			LogConfig: container.LogConfig{Type: "json-file"},
		},
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if _, err := r.docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Warn("retirer un conteneur jetable", "erreur", err)
		}
	}()
	wait := r.docker.ContainerWait(ctx, made.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := r.docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		return nil, err
	}
	var code int64
	select {
	case err := <-wait.Error:
		return nil, err
	case end := <-wait.Result:
		code = end.StatusCode
	}
	logs, err := r.docker.ContainerLogs(ctx, made.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return nil, err
	}
	defer logs.Close()
	var out, problems bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &problems, logs); err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("code %d, %s", code, strings.TrimSpace(problems.String()))
	}
	return out.Bytes(), nil
}

// ownImage est l'image avec laquelle cet agent tourne.
func (r *Reader) ownImage(ctx context.Context) (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", err
	}
	self, err := r.docker.ContainerInspect(ctx, host, client.ContainerInspectOptions{})
	if err != nil {
		return "", fmt.Errorf("retrouver l'image de Nexora : %w", err)
	}
	return self.Container.Image, nil
}
