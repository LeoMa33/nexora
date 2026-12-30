package swarm

import (
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/swarm"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestNodeRefusal(t *testing.T) {
	node := func(id string, leads bool, a swarm.NodeAvailability) swarm.Node {
		n := swarm.Node{ID: id, Spec: swarm.NodeSpec{Availability: a}, Status: swarm.NodeStatus{State: swarm.NodeStateReady}}
		if leads {
			n.ManagerStatus = &swarm.ManagerStatus{}
		}
		return n
	}
	a, b, c := node("a", true, "active"), node("b", true, "active"), node("c", false, "active")
	paused, down := node("b", false, "pause"), node("b", true, "active")
	down.Status.State = swarm.NodeStateDown
	drain, demote := core.NodeOrder{Available: "drain"}, core.NodeOrder{Role: "worker"}
	for name, x := range map[string]struct {
		all    []swarm.Node
		n      swarm.Node
		order  core.NodeOrder
		refuse bool
	}{
		"vider le seul serveur":              {[]swarm.Node{a}, a, drain, true},
		"vider avec un voisin en pause":      {[]swarm.Node{c, paused}, c, drain, true},
		"vider avec un voisin éteint":        {[]swarm.Node{c, down}, c, drain, true},
		"vider le serveur de Nexora":         {[]swarm.Node{a, b}, a, drain, true},
		"vider un autre serveur":             {[]swarm.Node{a, b}, b, drain, false},
		"mettre en pause":                    {[]swarm.Node{a}, a, core.NodeOrder{Available: "pause"}, false},
		"retirer le seul manager":            {[]swarm.Node{b, c}, b, demote, true},
		"retirer un manager sur deux":        {[]swarm.Node{a, b}, b, demote, false},
		"retirer le rôle à celui de Nexora":  {[]swarm.Node{a, b}, a, demote, true},
		"retirer un manager, l'autre éteint": {[]swarm.Node{node("d", true, "active"), down}, node("d", true, "active"), demote, true},
	} {
		if err := nodeRefusal(x.all, x.n, "a", x.order); (err != nil) != x.refuse {
			t.Errorf("%s : %v", name, err)
		}
	}
}

func TestWasteRules(t *testing.T) {
	stopped := func(state container.ContainerState, label string) container.Summary {
		return container.Summary{State: state, Labels: map[string]string{label: "x"}}
	}
	for name, x := range map[string]struct {
		c    container.Summary
		want bool
	}{
		"arrêté":         {stopped(container.StateExited, "autre"), true},
		"en marche":      {stopped(container.StateRunning, "autre"), false},
		"projet Compose": {stopped(container.StateExited, labelProject), false},
		"tâche Swarm":    {stopped(container.StateExited, labelService), false},
	} {
		if idle(x.c) != x.want {
			t.Errorf("%s : %v", name, !x.want)
		}
	}
	from := image.Summary{Descriptor: &ocispec.Descriptor{}, Manifests: []image.ManifestSummary{{ImageData: &image.ImageProperties{
		Identity: &image.Identity{Pull: []image.PullIdentity{{Repository: "docker.io/library/redis"}}},
	}}}}
	if !pulled(from) || !pulled(image.Summary{RepoDigests: []string{"redis@sha256:a"}}) {
		t.Error("une image téléchargée passe pour construite ici")
	}
	// Le stockage récent donne une empreinte même à une image construite ici.
	if pulled(image.Summary{Descriptor: &ocispec.Descriptor{}, RepoDigests: []string{"nexora@sha256:a"}}) || pulled(image.Summary{}) {
		t.Error("une image construite ici passe pour téléchargée")
	}
}
