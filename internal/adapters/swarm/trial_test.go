package swarm

import (
	"testing"

	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestTrialSpec(t *testing.T) {
	s := swarm.Service{ID: "a"}
	s.Spec.Name = "club_site"
	s.Spec.Labels = map[string]string{"traefik.enable": "true", "equipe": "web"}
	s.Spec.TaskTemplate.ContainerSpec = &swarm.ContainerSpec{Image: "nginx:1.27"}
	s.Spec.TaskTemplate.Networks = []swarm.NetworkAttachmentConfig{{Target: "n", Aliases: []string{"site"}}}
	s.Spec.EndpointSpec = &swarm.EndpointSpec{Ports: []swarm.PortConfig{{PublishedPort: 80, TargetPort: 80}}}

	got := trialSpec(s, core.TrialOrder{Mode: core.TrialCanary, Image: "nginx:1.28", Auto: true})
	if got.Name != "club_site"+core.TrialSuffix || got.TaskTemplate.ContainerSpec.Image != "nginx:1.28" {
		t.Errorf("mauvaise copie : %s %s", got.Name, got.TaskTemplate.ContainerSpec.Image)
	}
	if len(got.EndpointSpec.Ports) != 0 || got.TaskTemplate.Networks[0].Aliases != nil {
		t.Error("la copie ne doit prendre ni port ni nom de l'original")
	}
	if got.Labels["traefik.enable"] != "" || got.Labels["equipe"] != "web" {
		t.Errorf("étiquettes : %v", got.Labels)
	}
	if x := trialOf(got.Labels); x == nil || x.Of != "a" || x.Mode != core.TrialCanary || x.Step != core.TrialStarting || !x.Auto {
		t.Errorf("l'essai ne se relit pas : %+v", x)
	}
	// L'original reste intact.
	if len(s.Spec.EndpointSpec.Ports) != 1 || s.Spec.TaskTemplate.Networks[0].Aliases == nil || s.Spec.TaskTemplate.ContainerSpec.Image != "nginx:1.27" {
		t.Error("la copie a changé l'original")
	}
}
