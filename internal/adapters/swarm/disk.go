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
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// SaveDir est le dossier du serveur où Nexora garde ses copies.
const SaveDir = "/var/lib/nexora/save"

// disk lit et écrit dans un dossier du serveur. Il passe par un conteneur
// jamais démarré : l'agent n'a ainsi aucun dossier du serveur monté, et Docker
// crée le dossier s'il manque, sur n'importe quel serveur du cluster.
type disk interface {
	read(ctx context.Context, name string) ([]byte, error) // nil si absent
	write(ctx context.Context, files map[string][]byte) error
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
