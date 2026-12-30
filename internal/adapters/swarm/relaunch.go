package swarm

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

var (
	databaseImage = regexp.MustCompile(`postgres|postgis|timescale|pgvector|mariadb|mysql|percona|mongo|redis|valkey|elasticsearch|opensearch|influxdb|clickhouse|rabbitmq|etcd|minio`)
	proxyImage    = regexp.MustCompile(`nginx-proxy|npmplus|traefik|caddy|haproxy|swag|zoraxy`)
	npmImage      = regexp.MustCompile(`nginx-proxy-manager`)
)

// npmReady attend la première réponse de NPM, puis ne le juge plus : une panne
// de son interface ne doit pas faire relancer un proxy qui marche.
const npmReady = `[ -f /tmp/nexora-pret ] && exit 0; t=$(command -v check-health) || exit 0; "$t" >/dev/null && touch /tmp/nexora-pret`

// relaunchOf dit si Swarm peut lancer la nouvelle copie d'un service avant
// d'arrêter l'ancienne, et ce qui l'en empêche.
func relaunchOf(spec swarm.ServiceSpec, health bool) core.RelaunchPlan {
	c := spec.TaskTemplate.ContainerSpec
	if c == nil || spec.Mode.Replicated == nil {
		return core.RelaunchPlan{Mode: core.RelaunchCut, Reason: "Il a une seule copie par serveur."}
	}
	free := core.RelaunchPlan{Mode: core.RelaunchBrief}
	if hasHealth(c) || (c.Healthcheck == nil && (health || npmImage.MatchString(c.Image))) {
		free.Mode = core.RelaunchSmooth
	}
	if e := spec.EndpointSpec; e != nil && slices.ContainsFunc(e.Ports, func(p swarm.PortConfig) bool { return p.PublishMode == swarm.PortConfigPublishModeHost }) {
		return core.RelaunchPlan{Mode: core.RelaunchCut, Reason: "Il occupe un port du serveur, que deux copies ne peuvent pas partager."}
	}
	writes := false
	for _, m := range c.Mounts {
		writes = writes || (!m.ReadOnly && (m.Type == "volume" || m.Type == "bind"))
	}
	switch {
	case !writes, isProxy(spec):
		return free
	case databaseImage.MatchString(c.Image):
		return core.RelaunchPlan{Mode: core.RelaunchCut, Reason: "Deux copies d'une base sur les mêmes données pourraient les abîmer."}
	case replicas(spec) > 1:
		return free // ses copies partagent déjà le volume
	}
	return core.RelaunchPlan{Mode: core.RelaunchCut, Reason: "Il écrit dans un volume, que deux copies partageraient un instant.", Optional: true}
}

// isProxy reconnaît un reverse proxy à son image ou au port 443, comme la carte.
func isProxy(spec swarm.ServiceSpec) bool {
	c, e := spec.TaskTemplate.ContainerSpec, spec.EndpointSpec
	return proxyImage.MatchString(c.Image) || (e != nil && slices.ContainsFunc(e.Ports, func(p swarm.PortConfig) bool { return p.PublishedPort == 443 }))
}

func hasHealth(c *swarm.ContainerSpec) bool {
	return c.Healthcheck != nil && len(c.Healthcheck.Test) > 0 && c.Healthcheck.Test[0] != "NONE"
}

func replicas(spec swarm.ServiceSpec) uint64 {
	if m := spec.Mode.Replicated; m != nil && m.Replicas != nil {
		return *m.Replicas
	}
	return 1
}

func (r *Reader) imageHealth(ctx context.Context, spec swarm.ServiceSpec) bool {
	if c := spec.TaskTemplate.ContainerSpec; c != nil && c.Healthcheck == nil {
		return r.image(ctx, c.Image).health
	}
	return false
}

// soften prépare une relance pour que le service reste joignable. S'il y a un
// risque pour ses données, il ne le fait que sur demande.
func (r *Reader) soften(ctx context.Context, s *swarm.Service, overlap bool) {
	health := r.imageHealth(ctx, s.Spec)
	plan := relaunchOf(s.Spec, health)
	if plan.Mode == core.RelaunchCut && (!plan.Optional || !overlap) {
		return
	}
	setOrder(&s.Spec, swarm.UpdateOrderStartFirst)
	announce(&s.Spec, health)
}

// setOrder vaut aussi pour un retour en arrière automatique.
func setOrder(spec *swarm.ServiceSpec, order swarm.UpdateOrder) {
	for _, u := range []**swarm.UpdateConfig{&spec.UpdateConfig, &spec.RollbackConfig} {
		if *u == nil {
			*u = &swarm.UpdateConfig{Parallelism: 1}
		}
		(*u).Order = order
		// Zéro relance toutes les copies à la fois.
		if (*u).Parallelism == 0 {
			(*u).Parallelism = 1
		}
	}
}

// announce apprend à Swarm quand NPM est prêt : sans cela, l'ancienne copie
// s'arrêterait avant que la nouvelle ne réponde.
func announce(spec *swarm.ServiceSpec, health bool) {
	c := spec.TaskTemplate.ContainerSpec
	if c == nil || health || c.Healthcheck != nil || !npmImage.MatchString(c.Image) {
		return
	}
	c.Healthcheck = &container.HealthConfig{
		Test: []string{"CMD-SHELL", npmReady}, Interval: 3 * time.Second, Timeout: 10 * time.Second,
		StartPeriod: 3 * time.Minute, Retries: 5,
	}
}
