package swarm

import (
	"net/netip"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"

	"github.com/LeoMa33/nexora/internal/core"
)

func composed(state container.State) container.InspectResponse {
	return container.InspectResponse{
		ID: "x", Name: "/admin-portainer-1", Created: "2026-12-30T10:00:00Z", State: &state,
		HostConfig:      &container.HostConfig{},
		NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"admin": {NetworkID: "n1", Aliases: []string{"alias"}}}},
		Config: &container.Config{
			Image: "portainer/portainer-ce:2", Env: []string{"PATH=/bin", "DB_PASSWORD=x", "DB_HOST=db"},
			Labels: map[string]string{labelProject: "admin", labelComposed: "portainer", labelNumber: "1"},
		},
	}
}

func TestLocalPortIsNotOpen(t *testing.T) {
	c := composed(container.State{Running: true})
	port := network.MustParsePort("9000/tcp")
	c.NetworkSettings.Ports = network.PortMap{port: {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "9000"}}}
	s, src := mapCompose("id", "node", []container.InspectResponse{c}, []string{"PATH=/bin"}, nil, time.Now())
	if len(s.Ports) != 1 || !s.Ports[0].Local || s.Ports[0].Address != "127.0.0.1" {
		t.Fatalf("port local mal lu : %+v", s.Ports)
	}
	if s.Name != "admin_portainer" || s.Stack != "admin" || s.State != core.StateOK || s.Networks[0] != "n1" {
		t.Fatalf("service mal lu : %+v", s)
	}
	if len(s.Env) != 2 || !s.Env[0].Hidden || s.Env[0].Value != "" {
		t.Fatalf("variables mal lues : %+v", s.Env)
	}
	if len(src.Names["n1"]) != 3 {
		t.Fatalf("noms joignables : %v", src.Names)
	}

	c.NetworkSettings.Ports = network.PortMap{port: {{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: "9000"}, {HostIP: netip.MustParseAddr("::"), HostPort: "9000"}}}
	s, _ = mapCompose("id", "node", []container.InspectResponse{c}, nil, nil, time.Now())
	if len(s.Ports) != 1 || s.Ports[0].Local {
		t.Fatalf("un port ouvert partout ne compte qu'une fois : %+v", s.Ports)
	}
}

func TestIsolatedContainersShareNothing(t *testing.T) {
	for name, want := range map[string]int{"none": 0, "bridge": 1, "host": 1} {
		c := composed(container.State{Running: true})
		c.NetworkSettings.Networks = map[string]*network.EndpointSettings{name: {NetworkID: "id"}}
		s, src := mapCompose("id", "node", []container.InspectResponse{c}, nil, nil, time.Now())
		if len(s.Networks) != want || len(src.Names) != 0 {
			t.Errorf("%s : réseaux %v, noms %v", name, s.Networks, src.Names)
		}
	}
}

func TestContainerStates(t *testing.T) {
	recent := time.Now().Format(time.RFC3339Nano)
	for name, c := range map[string]struct {
		state container.State
		want  core.ServiceState
	}{
		"en marche":      {container.State{Running: true}, core.StateOK},
		"arrêt demandé":  {container.State{ExitCode: 137}, core.StateStopped},
		"erreur":         {container.State{ExitCode: 1}, core.StateDown},
		"mémoire":        {container.State{ExitCode: 137, OOMKilled: true}, core.StateDown},
		"boucle":         {container.State{Running: true, Restarting: true, ExitCode: 1}, core.StateDown},
		"santé en échec": {container.State{Running: true, StartedAt: recent, Health: &container.Health{Status: container.Unhealthy}}, core.StateDegraded},
	} {
		s, _ := mapCompose("id", "n", []container.InspectResponse{composed(c.state)}, nil, nil, time.Now())
		if s.State != c.want {
			t.Errorf("%s : attendu %s, reçu %s", name, c.want, s.State)
		}
	}
}

func TestComposeIDIgnoresOneOffRuns(t *testing.T) {
	l := map[string]string{labelProject: "p", labelComposed: "s"}
	id := composeID("n", l)
	if len(id) != 25 || id != composeID("n", l) || id == composeID("autre", l) {
		t.Fatalf("identifiant instable : %q", id)
	}
	l[labelOneOff] = "True"
	if composeID("n", l) != "" || composeID("n", nil) != "" {
		t.Fatal("un conteneur ponctuel n'est pas un service")
	}
}
