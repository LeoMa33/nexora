package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/flaws"
)

const scanVolume = "nexora_failles"

// trivy est désigné par son empreinte : une version remplacée après coup dans
// le registre n'est jamais lancée. Les essais prennent une autre image.
var trivy = "aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"

// Scan donne une copie de l'image à Trivy, qui n'a accès ni à Docker, ni aux
// réseaux de vos services, ni à un identifiant.
func (r *Reader) Scan(ctx context.Context, o core.ScanOrder) (core.Scan, error) {
	var out core.Scan
	local, err := r.localImage(ctx, o.Image)
	if o.Pull && errors.As(err, new(core.Refusal)) {
		if err := r.pull(ctx, o.Image, o.Auth); err != nil {
			return out, core.Refusal("Cette image n'a pas pu être téléchargée pour la recherche : registre privé ou injoignable.")
		}
		defer func() {
			// Sans force : si un service s'en sert entre-temps, elle reste.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if _, err := r.docker.ImageRemove(ctx, o.Image, client.ImageRemoveOptions{}); err != nil {
				slog.Warn("retirer l'image d'une recherche", "image", o.Image, "erreur", err)
			}
		}()
		local, err = r.localImage(ctx, o.Image)
	}
	if err != nil {
		return out, err
	}
	if _, err := r.docker.ImageInspect(ctx, trivy); errdefs.IsNotFound(err) {
		if err := r.pull(ctx, trivy, nil); err != nil {
			return out, core.Refusal("L'outil de recherche (Trivy) n'a pas pu être téléchargé.")
		}
	} else if err != nil {
		return out, err
	}
	if _, err := r.docker.VolumeCreate(ctx, client.VolumeCreateOptions{Name: scanVolume, Labels: map[string]string{labelStack: ownStack}}); err != nil {
		return out, err
	}
	work := []mount.Mount{{Type: mount.TypeVolume, Source: scanVolume, Target: flaws.Dir}}
	saved, err := r.docker.ImageSave(ctx, []string{local})
	if err != nil {
		return out, err
	}
	defer saved.Close()
	own := func(j job) (string, error) {
		text, problems, code, err := r.job(ctx, j)
		if err == nil && code != 0 {
			err = fmt.Errorf("%s : %s", strings.Join(j.args, " "), strings.TrimSpace(problems))
		}
		return text, err
	}
	if _, err := own(job{args: []string{"flaws", "put"}, mounts: work, stdin: saved}); err != nil {
		return out, err
	}
	_, problems, code, err := r.job(ctx, job{
		image: trivy, network: "bridge", memory: 3 << 29, mounts: work,
		// Les fichiers extraits vont sur le disque, pas en mémoire.
		env: []string{"TMPDIR=" + flaws.Dir},
		args: []string{"image", "--input", flaws.Image, "--format", "json", "--output", flaws.Report, "--scanners", "vuln",
			"--quiet", "--parallel", "1", "--disable-telemetry", "--skip-version-check", "--cache-dir", flaws.Cache, "--timeout", "4m"},
	})
	if err != nil {
		return out, err
	}
	if code != 0 {
		slog.Warn("chercher des failles", "image", o.Image, "code", code, "erreur", strings.TrimSpace(problems))
		switch {
		case code == 137:
			return out, core.Refusal("Cette image est trop grosse : sa lecture demande plus de 1,5 Go de mémoire.")
		case strings.Contains(problems, "no space left"):
			return out, core.Refusal("Il n'y a plus assez de place sur le disque. La recherche en demande environ 2 Go, rendus ensuite.")
		case strings.Contains(problems, "vulnerability DB"):
			return out, core.Refusal("La liste des failles n'a pas pu être téléchargée.")
		}
		return out, core.Refusal("Trivy n'a pas pu lire cette image.")
	}
	text, err := own(job{args: []string{"flaws", "sum"}, mounts: work})
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal([]byte(text), &out)
}

// localImage retrouve une image sur ce serveur, par son empreinte puis par son nom.
func (r *Reader) localImage(ctx context.Context, image string) (string, error) {
	name, _, _ := strings.Cut(image, "@")
	for _, n := range []string{image, name} {
		if res, err := r.docker.ImageInspect(ctx, n); err == nil {
			return res.ID, nil
		} else if !errdefs.IsNotFound(err) && !errdefs.IsInvalidArgument(err) {
			return "", err
		}
	}
	return "", core.Refusal("Cette image n'est plus sur le serveur. Relancez le service, puis réessayez.")
}

// EndScans efface la liste des failles, qui prend plus d'un gigaoctet et vieillit vite.
func (r *Reader) EndScans(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := r.docker.VolumeRemove(ctx, scanVolume, client.VolumeRemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}
