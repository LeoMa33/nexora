package swarm

import (
	"context"
	"maps"
	"strconv"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelTrial = "nexora.essai.de" // service que cette version remplacera
	labelMode  = "nexora.essai.mode"
	labelStep  = "nexora.essai.etape"
	labelShare = "nexora.essai.part"
	labelAuto  = "nexora.essai.auto"
	labelHalt  = "nexora.essai.arret"
)

func trialLabels(t core.Trial) map[string]string {
	return map[string]string{labelTrial: t.Of, labelMode: string(t.Mode), labelStep: string(t.Step),
		labelShare: strconv.Itoa(t.Share), labelAuto: strconv.FormatBool(t.Auto), labelHalt: t.Halted}
}

func trialOf(labels map[string]string) *core.Trial {
	if labels[labelTrial] == "" {
		return nil
	}
	share, _ := strconv.Atoi(labels[labelShare])
	return &core.Trial{Of: labels[labelTrial], Mode: core.TrialMode(labels[labelMode]), Step: core.TrialStep(labels[labelStep]),
		Share: share, Auto: labels[labelAuto] == "true", Halted: labels[labelHalt]}
}

// trialSpec copie un service pour sa nouvelle version. Elle a les mêmes réglages
// et les mêmes réseaux, mais aucun port ouvert et aucun nom en commun : seul
// NPM lui envoie des visiteurs.
func trialSpec(s swarm.Service, o core.TrialOrder) swarm.ServiceSpec {
	spec := cloneSpec(s.Spec)
	spec.Name += core.TrialSuffix
	// Un autre proxy lit parfois ses règles dans les étiquettes.
	plain := func(labels map[string]string) map[string]string {
		out := maps.Clone(labels)
		maps.DeleteFunc(out, func(k, _ string) bool { return strings.HasPrefix(k, "traefik.") || strings.HasPrefix(k, "caddy") })
		if out == nil {
			out = map[string]string{}
		}
		return out
	}
	spec.Labels = plain(spec.Labels)
	maps.Copy(spec.Labels, trialLabels(core.Trial{Of: s.ID, Mode: o.Mode, Step: core.TrialStarting, Auto: o.Auto}))
	c := spec.TaskTemplate.ContainerSpec
	c.Labels, c.Image = plain(c.Labels), o.Image
	if spec.EndpointSpec != nil {
		spec.EndpointSpec.Ports = nil
	}
	for i := range spec.TaskTemplate.Networks {
		spec.TaskTemplate.Networks[i].Aliases = nil
	}
	return spec
}

// StartTrial lance la nouvelle version d'un service à côté de lui.
func (r *Reader) StartTrial(ctx context.Context, id string, o core.TrialOrder) (core.Created, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.Created{}, core.ErrNotFound
	}
	if err != nil {
		return core.Created{}, err
	}
	s := res.Service
	if isOwn(s.Spec.Name, s.Spec.Labels) {
		return core.Created{}, errOwn
	}
	if s.Spec.TaskTemplate.ContainerSpec == nil || s.Spec.Mode.Replicated == nil {
		return core.Created{}, core.Refusal("Ce type de service ne peut pas avoir deux versions à la fois.")
	}
	auth := encodeAuth(o.Auth)
	made, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: trialSpec(s, o), EncodedRegistryAuth: auth, QueryRegistry: true})
	if err != nil {
		return core.Created{}, explain(err)
	}
	return core.Created{ID: made.ID}, nil
}

// NoteTrial change les étiquettes du service, pas celles de ses conteneurs :
// Swarm ne relance rien.
func (r *Reader) NoteTrial(ctx context.Context, id string, t core.Trial) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	s := res.Service
	if s.Spec.Labels[labelTrial] == "" {
		return core.ErrNotFound
	}
	t.Of = s.Spec.Labels[labelTrial]
	maps.Copy(s.Spec.Labels, trialLabels(t))
	_, err = r.docker.ServiceUpdate(ctx, id, client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, RegistryAuthFrom: swarm.RegistryAuthFromSpec})
	return err
}
