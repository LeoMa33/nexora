package swarm

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/registry"
)

const (
	roleSweep  = "sweep"
	labelSweep = "nexora.sweep" // service arrêté pendant le nettoyage
	maxConfig  = 1 << 20
	cellar     = "/registre"
)

var _ core.Sweeper = (*Reader)(nil)

// shelfHouse est un registre qui tourne sur ce serveur.
type shelfHouse struct {
	id     string
	box    container.InspectResponse
	config string // chemin de sa configuration dans le conteneur
	text   []byte
	mounts []mount.Mount
	root   mount.Mount // ce qui contient les images
	sub    string      // leur dossier à l'intérieur
}

// SweepRegistry passe le nettoyeur du registre lui-même, dans une copie jetable
// de son conteneur. Un envoi d'image pendant ce temps serait abîmé : pour de
// bon, le registre est donc arrêté, puis relancé quoi qu'il arrive.
func (r *Reader) SweepRegistry(ctx context.Context, id string, o core.SweepOrder) (core.Sweep, error) {
	h, err := r.house(ctx, id)
	if err != nil {
		return core.Sweep{}, err
	}
	plan, _, err := r.sweepPlan(ctx, h, o)
	if err != nil || !o.Apply {
		return plan, err
	}
	switch {
	case o.Untagged && !plan.Untagged:
		return plan, core.Refusal("Cette version du registre abîmerait les images prévues pour plusieurs types de processeur. Passez à registry:3 pour retirer les versions sans étiquette.")
	case len(plan.Kept) > 0:
		return plan, core.Refusal("Des services utilisent encore des versions sans étiquette. Rien n'a été supprimé.")
	case plan.Blobs == 0 && len(plan.Images) == 0 && (!o.Names || len(plan.Empty) == 0):
		return plan, core.Refusal("Il n'y a rien à libérer.")
	}
	if err := r.RunService(ctx, id, core.ServiceOrder{Action: core.ActionStop}); err != nil {
		return plan, err
	}
	defer func() {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := r.RunService(back, id, core.ServiceOrder{Action: core.ActionStart}); err != nil {
			slog.Error("relancer le registre après son nettoyage", "erreur", err)
		}
	}()
	if err := r.closed(ctx, h); err != nil {
		return plan, err
	}
	// Une image a pu arriver depuis l'aperçu : refaire le compte, registre arrêté.
	plan, found, err := r.sweepPlan(ctx, h, o)
	if err != nil {
		return plan, err
	}
	if len(plan.Kept) > 0 {
		return plan, core.Refusal("Des services utilisent encore des versions sans étiquette. Rien n'a été supprimé.")
	}
	if _, err := r.collect(ctx, h, o.Untagged, false); err != nil {
		return plan, err
	}
	if o.Names && len(plan.Empty) > 0 {
		root := h.root
		root.Target = cellar
		_, problems, code, err := r.job(ctx, job{args: []string{"registry-drop", path.Join(cellar, h.sub)}, mounts: []mount.Mount{root},
			stdin: strings.NewReader(strings.Join(plan.Empty, "\n")), labels: h.labels()})
		if err == nil && code != 0 {
			err = fmt.Errorf("retirer des noms d'image : %s", strings.TrimSpace(problems))
		}
		if err != nil {
			return plan, err
		}
	}
	left, err := r.weigh(ctx, h, found)
	if err != nil {
		return plan, err
	}
	plan.Bytes, plan.Total = plan.Total-left.Total, left.Total
	return plan, nil
}

// labels permet de relancer le registre si l'agent s'arrête en plein nettoyage.
func (h shelfHouse) labels() map[string]string {
	return map[string]string{labelRole: roleSweep, labelSweep: h.id}
}

// closed attend que plus aucun conteneur n'écrive dans le registre.
func (r *Reader) closed(ctx context.Context, h shelfHouse) error {
	for range 60 {
		users, err := r.writers(ctx, h)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return core.Refusal("Le registre ne s'est pas arrêté. Rien n'a été supprimé.")
}

// writers liste les conteneurs en marche qui voient les images du registre.
func (r *Reader) writers(ctx context.Context, h shelfHouse) ([]string, error) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, c := range list.Items {
		for _, m := range c.Mounts {
			if m.RW && (h.root.Type == mount.TypeVolume && m.Name == h.root.Source || h.root.Type == mount.TypeBind && m.Source == h.root.Source) {
				out = append(out, c.ID)
				break
			}
		}
	}
	return out, nil
}

func (r *Reader) house(ctx context.Context, id string) (shelfHouse, error) {
	h := shelfHouse{id: id}
	composed, err := r.composeContainers(ctx)
	if err != nil {
		return h, err
	}
	list := composed[id]
	if list == nil {
		res, err := r.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", labelService+"="+id)})
		if err != nil {
			return h, err
		}
		list = res.Items
	}
	list = slices.DeleteFunc(list, func(c container.Summary) bool { return c.State != container.StateRunning })
	if len(list) == 0 {
		return h, core.Refusal("Ce registre ne tourne pas sur le serveur que Nexora interroge. Démarrez-le, puis réessayez.")
	}
	res, err := r.docker.ContainerInspect(ctx, list[0].ID, client.ContainerInspectOptions{})
	if err != nil {
		return h, err
	}
	h.box = res.Container
	if h.box.Config == nil || !registry.IsServer(h.box.Config.Image) {
		return h, core.Refusal("Ce service n'est pas un registre d'images.")
	}
	for _, a := range slices.Concat(h.box.Config.Entrypoint, h.box.Config.Cmd) {
		if strings.HasSuffix(a, ".yml") || strings.HasSuffix(a, ".yaml") {
			h.config = a
		}
	}
	if h.config == "" {
		return h, core.Refusal("La configuration de ce registre est introuvable.")
	}
	if h.text, err = r.readFrom(ctx, h.box.ID, h.config); err != nil {
		return h, fmt.Errorf("lire la configuration du registre : %w", err)
	}
	root, err := registry.Room(h.text, h.box.Config.Env)
	if err != nil {
		return h, err
	}
	for _, m := range h.box.Mounts {
		x := mount.Mount{Type: m.Type, Source: m.Source, Target: m.Destination}
		if m.Type == mount.TypeVolume {
			x.Source = m.Name
		} else if m.Type != mount.TypeBind {
			continue
		}
		h.mounts = append(h.mounts, x)
		if rel, ok := inside(m.Destination, root); ok && len(m.Destination) > len(h.root.Target) {
			h.root, h.sub = x, rel
		}
	}
	if h.root.Target == "" {
		return h, core.Refusal("Ce registre garde ses images dans son conteneur : elles disparaîtraient avec lui. Donnez-lui d'abord un volume sur " + root + ".")
	}
	users, err := r.writers(ctx, h)
	if err != nil {
		return h, err
	}
	if len(users) > len(list) {
		return h, core.Refusal("Un autre conteneur écrit aussi dans le stockage de ce registre. Arrêtez-le d'abord, sinon le nettoyage pourrait abîmer des images.")
	}
	return h, nil
}

func inside(dir, target string) (string, bool) {
	dir = path.Clean(dir)
	if dir == target {
		return "", true
	}
	return strings.CutPrefix(target, strings.TrimSuffix(dir, "/")+"/")
}

// readFrom lit un petit fichier d'un conteneur, sans y lancer de commande.
func (r *Reader) readFrom(ctx context.Context, id, file string) ([]byte, error) {
	res, err := r.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: file})
	if err != nil {
		return nil, err
	}
	defer res.Content.Close()
	t := tar.NewReader(res.Content)
	head, err := t.Next()
	if err != nil {
		return nil, err
	}
	if head.Typeflag != tar.TypeReg || head.Size > maxConfig {
		return nil, core.Refusal("La configuration de ce registre n'est pas un fichier simple.")
	}
	return io.ReadAll(t)
}

// collect lance le nettoyeur. À blanc, il ne voit les images qu'en lecture.
func (r *Reader) collect(ctx context.Context, h shelfHouse, untagged, dry bool) (string, error) {
	args := []string{"garbage-collect"}
	if dry {
		args = append(args, "--dry-run")
	}
	if untagged {
		args = append(args, "--delete-untagged")
	}
	j := job{image: h.box.Image, entry: "registry", args: append(args, "/dev/stdin"), stdin: bytes.NewReader(h.text), env: h.box.Config.Env}
	for _, m := range h.mounts {
		m.ReadOnly = dry || m.Target != h.root.Target
		j.mounts = append(j.mounts, m)
	}
	if !dry {
		j.labels = h.labels()
	}
	out, problems, code, err := r.job(ctx, j)
	// Un registre qui n'a jamais reçu d'image n'a pas encore ce dossier.
	if err == nil && code != 0 && strings.Contains(problems, "Path not found: /docker/registry/v2/repositories") {
		return "", nil
	}
	if err == nil && code != 0 {
		slog.Error("nettoyer un registre", "code", code, "erreur", problems)
		err = core.Refusal("Le nettoyeur du registre a échoué : " + lastLine(problems))
	}
	return out, err
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return lines[len(lines)-1]
}

func (r *Reader) sweepPlan(ctx context.Context, h shelfHouse, o core.SweepOrder) (plan core.Sweep, blobs []string, err error) {
	plan = core.Sweep{Images: []string{}, Kept: []string{}, Empty: []string{}}
	said, _, _, err := r.job(ctx, job{image: h.box.Image, entry: "registry", args: []string{"--version"}, env: h.box.Config.Env})
	if err != nil {
		return plan, nil, err
	}
	plan.Version, plan.Untagged = registry.Safe(said)
	text, err := r.collect(ctx, h, o.Untagged && plan.Untagged, true)
	if err != nil {
		return plan, nil, err
	}
	blobs, plan.Images = registry.ReadSweep(text)
	plan.Blobs = len(blobs)
	for _, i := range plan.Images {
		if _, digest, _ := strings.Cut(i, "@"); slices.Contains(o.Keep, digest) {
			plan.Kept = append(plan.Kept, i)
		}
	}
	m, err := r.weigh(ctx, h, blobs)
	if err != nil {
		return plan, blobs, err
	}
	plan.Bytes, plan.Total, plan.Empty = m.Asked, m.Total, m.Hollow(plan.Images)
	if o.Apply || o.Untagged || !plan.Untagged {
		return plan, blobs, nil
	}
	// Dire ce que l'autre choix rapporterait : une image multi-processeur
	// supprimée laisse ses parties derrière elle, sans étiquette.
	if text, err = r.collect(ctx, h, true, true); err != nil {
		return plan, blobs, err
	}
	all, _ := registry.ReadSweep(text)
	m, err = r.weigh(ctx, h, all)
	plan.More = max(0, m.Asked-plan.Bytes)
	return plan, blobs, err
}

func (r *Reader) weigh(ctx context.Context, h shelfHouse, blobs []string) (registry.Measure, error) {
	var m registry.Measure
	in := h.root
	in.Target, in.ReadOnly = cellar, true
	out, problems, code, err := r.job(ctx, job{args: []string{"registry-size", path.Join(cellar, h.sub)}, mounts: []mount.Mount{in}, stdin: strings.NewReader(strings.Join(blobs, "\n"))})
	if err == nil && code != 0 {
		err = fmt.Errorf("peser le registre : %s", strings.TrimSpace(problems))
	}
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal([]byte(out), &m)
}

// mendSweep relance un registre qu'un arrêt brutal de l'agent aurait laissé éteint.
func (r *Reader) mendSweep(ctx context.Context) {
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelRole+"="+roleSweep)})
	if err != nil {
		slog.Error("chercher un nettoyage interrompu", "erreur", err)
		return
	}
	for _, c := range list.Items {
		if _, err := r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			slog.Error("retirer un nettoyage interrompu", "erreur", err)
		}
		if err := r.RunService(ctx, c.Labels[labelSweep], core.ServiceOrder{Action: core.ActionStart}); err != nil {
			slog.Error("relancer le registre", "erreur", err)
		}
	}
}
