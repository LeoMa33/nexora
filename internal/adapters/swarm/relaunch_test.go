package swarm

import (
	"testing"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestRelaunchOf(t *testing.T) {
	data := []mount.Mount{{Type: mount.TypeVolume, Source: "d", Target: "/d"}}
	for _, c := range []struct {
		name, image string
		mounts      []mount.Mount
		port        swarm.PortConfigPublishMode
		health      bool
		replicas    uint64
		mode        core.RelaunchMode
		optional    bool
	}{
		{"sans données", "site:1", nil, "", false, 1, core.RelaunchBrief, false},
		{"avec contrôle de santé", "site:1", nil, "", true, 1, core.RelaunchSmooth, false},
		{"NPM", "jc21/nginx-proxy-manager:2", data, swarm.PortConfigPublishModeIngress, false, 1, core.RelaunchSmooth, false},
		{"NPM sur un port du serveur", "jc21/nginx-proxy-manager:2", data, swarm.PortConfigPublishModeHost, false, 1, core.RelaunchCut, false},
		{"proxy maison sur 443", "moi/proxy:1", data, swarm.PortConfigPublishModeIngress, false, 1, core.RelaunchBrief, false},
		{"base", "postgres:18", data, "", true, 1, core.RelaunchCut, false},
		{"volume", "site:1", data, "", true, 1, core.RelaunchCut, true},
		{"volume déjà partagé", "site:1", data, "", true, 2, core.RelaunchSmooth, false},
	} {
		s := replicated(c.replicas)
		s.Spec.TaskTemplate.ContainerSpec = &swarm.ContainerSpec{Image: c.image, Mounts: c.mounts}
		if c.port != "" {
			s.Spec.EndpointSpec = &swarm.EndpointSpec{Ports: []swarm.PortConfig{{PublishedPort: 443, PublishMode: c.port}}}
		}
		if got := relaunchOf(s.Spec, c.health); got.Mode != c.mode || got.Optional != c.optional {
			t.Errorf("%s : %+v", c.name, got)
		}
	}
}
