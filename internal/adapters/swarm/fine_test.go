package swarm

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

var wanted = core.Fine{
	Reserved: core.Limits{CPUs: 0.25, MemoryBytes: 64 << 20},
	Health:   core.Probe{Kind: core.ProbeCommand, Test: []string{"CMD-SHELL", "pg_isready"}, Every: 10, Wait: 5, Start: 20, Tries: 4, Restart: true},
	User:     "1000:1000", ReadOnly: true, NoNewPrivileges: true, DropAll: true, CapAdd: []string{"NET_BIND_SERVICE"}, Init: true, Grace: 45, Relaunch: core.RelaunchFailure,
}

func TestFineRoundTrip(t *testing.T) {
	grace := 1500 * time.Millisecond
	task := swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{
		CapabilityDrop: []string{"CAP_MKNOD"}, StopGracePeriod: &grace,
		Healthcheck: &container.HealthConfig{Test: []string{"CMD", "true"}, StartInterval: time.Second},
	}}
	before, _ := json.Marshal(task)
	fillFine(&task, fineOf(task))
	if after, _ := json.Marshal(task); string(after) != string(before) {
		t.Fatalf("un service relu tel quel change :\n%s\n%s", before, after)
	}
	fillFine(&task, wanted)
	if got := fineOf(task); !got.Same(wanted) {
		t.Fatalf("relu %+v", got)
	}
	c := task.ContainerSpec
	if len(c.CapabilityDrop) != 2 || c.CapabilityAdd[0] != "CAP_NET_BIND_SERVICE" || c.Healthcheck.StartInterval != time.Second {
		t.Errorf("droits %v %v, vérification %+v", c.CapabilityDrop, c.CapabilityAdd, c.Healthcheck)
	}
	fillFine(&task, core.Fine{Health: core.Probe{Kind: core.ProbeAuto}})
	if got := fineOf(task); !got.Same(core.Fine{}) {
		t.Errorf("tout retirer laisse %+v", got)
	}
}

// Chaque réglage fin se remet seul après un redéploiement.
func TestFineIsRemembered(t *testing.T) {
	spec := swarm.ServiceSpec{TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "x:1"}}}
	mine := cloneSpec(spec)
	fillFine(&mine.TaskTemplate, wanted)
	before, after := facetsOf(spec, names{}), facetsOf(mine, names{})
	n := 0
	for _, k := range keysOf(before, after) {
		if string(before[k]) == string(after[k]) {
			continue
		}
		n++
		if text, _ := describe(k, after[k]); text == "" {
			t.Errorf("%s n'est pas décrit", k)
		}
		if err := put(&spec, k, after[k], names{}, finder{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := fineOf(spec.TaskTemplate); n != 10 || !got.Same(wanted) {
		t.Errorf("%d réglages, remis %+v", n, got)
	}
}
