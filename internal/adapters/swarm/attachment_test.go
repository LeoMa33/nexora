package swarm

import (
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
)

func TestAttachment(t *testing.T) {
	task := func(state swarm.TaskState, nets ...string) swarm.Task {
		x := swarm.Task{DesiredState: swarm.TaskStateRunning, Status: swarm.TaskStatus{State: state}}
		for _, n := range nets {
			x.NetworksAttachments = append(x.NetworksAttachments, swarm.NetworkAttachment{Network: swarm.Network{ID: n}})
		}
		return x
	}
	broken := swarm.Task{DesiredState: swarm.TaskStateShutdown, Status: swarm.TaskStatus{State: swarm.TaskStateFailed, Err: "port déjà pris", Timestamp: time.Now()}}
	for name, c := range map[string]struct {
		nets  []string
		state swarm.UpdateState
		tasks []swarm.Task
		in    bool
		want  string
	}{
		"relié":              {[]string{"a"}, swarm.UpdateStateCompleted, []swarm.Task{task(swarm.TaskStateRunning, "a")}, true, "done"},
		"en cours":           {[]string{"a"}, swarm.UpdateStateUpdating, []swarm.Task{task(swarm.TaskStateRunning, "a")}, true, "pending"},
		"ancienne copie":     {[]string{"a"}, "", []swarm.Task{task(swarm.TaskStateRunning)}, true, "pending"},
		"copie qui démarre":  {[]string{"a"}, "", []swarm.Task{task(swarm.TaskStateStarting, "a")}, true, "pending"},
		"aucune copie":       {[]string{"a"}, "", nil, true, "done"},
		"annulé par Swarm":   {nil, swarm.UpdateStateRollbackCompleted, []swarm.Task{broken, task(swarm.TaskStateRunning)}, true, "failed"},
		"suspendu par Swarm": {[]string{"a"}, swarm.UpdateStatePaused, []swarm.Task{broken}, true, "failed"},
		"sorti":              {nil, swarm.UpdateStateCompleted, []swarm.Task{task(swarm.TaskStateRunning)}, false, "done"},
		"pas encore sorti":   {nil, "", []swarm.Task{task(swarm.TaskStateRunning, "a")}, false, "pending"},
	} {
		s := swarm.Service{}
		for _, n := range c.nets {
			s.Spec.TaskTemplate.Networks = append(s.Spec.TaskTemplate.Networks, swarm.NetworkAttachmentConfig{Target: n})
		}
		if c.state != "" {
			s.UpdateStatus = &swarm.UpdateStatus{State: c.state}
		}
		got := attachment(s, c.tasks, "a", c.in)
		if string(got.State) != c.want {
			t.Errorf("%s : %s, attendu %s", name, got.State, c.want)
		}
		if c.want == "failed" && !strings.Contains(got.Reason, "port déjà pris") {
			t.Errorf("%s : raison absente de %q", name, got.Reason)
		}
	}
}

// Docker n'écrit l'identifiant des réseaux d'un conteneur qu'à son démarrage.
func TestNetworkOfStoppedContainer(t *testing.T) {
	net := network.Network{ID: "id-a", Name: "partage"}
	c := container.Summary{NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{"partage": {}}}}
	if !on(c, net) {
		t.Error("le réseau d'un conteneur arrêté est ignoré")
	}
	if on(c, network.Network{ID: "id-b", Name: "autre"}) {
		t.Error("un autre réseau est accepté")
	}
}

func TestClosedMode(t *testing.T) {
	for mode, closed := range map[string]bool{"host": true, "none": true, "container:abc": true, "default": false, "projet_default": false} {
		if (closedMode(mode) != "") != closed {
			t.Errorf("%s : %q", mode, closedMode(mode))
		}
	}
}
