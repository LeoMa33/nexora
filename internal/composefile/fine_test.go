package composefile

import (
	"slices"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

const guarded = `services:
  base:
    image: postgres:18
    user: "${UID}"
    healthcheck:
      test: pg_isready -U $$POSTGRES_USER # prêt
      interval: 1m
      start_interval: 2s
    security_opt:
      - apparmor:unconfined
    cap_drop: [ALL]
    stop_grace_period: 1m30s
    mem_reservation: 64m
  libre:
    image: x:1
    healthcheck:
      test: ["CMD", "curl", "http://$HOTE"]
`

func TestFine(t *testing.T) {
	d, err := project("base", guarded).Draft()
	if err != nil {
		t.Fatal(err)
	}
	want := core.Fine{Relaunch: core.RelaunchNever, Reserved: core.Limits{MemoryBytes: 64 << 20}, User: "${UID}", DropAll: true, Grace: 90,
		Health: core.Probe{Kind: core.ProbeCommand, Test: []string{"CMD-SHELL", "pg_isready -U $POSTGRES_USER"}, Every: 60, Restart: true}}
	if !d.Fine.Same(want) || d.Check() != nil {
		t.Fatalf("lu %+v, %v", d.Fine, d.Check())
	}
	if l, _ := project("libre", guarded).Draft(); l.Fine.Health.Kind != core.ProbeKept {
		t.Errorf("une variable du projet doit être gardée : %+v", l.Fine.Health)
	}

	if got := edited(t, project("base", guarded), func(d *core.Draft) { d.Fine.Health.Every = 30 }); got != strings.Replace(guarded, "interval: 1m\n", "interval: 30s\n", 1) {
		t.Errorf("intervalle :\n%s", got)
	}
	got := edited(t, project("base", guarded), func(d *core.Draft) {
		d.Fine = core.Fine{Relaunch: core.RelaunchFailure, User: "70", ReadOnly: true, NoNewPrivileges: true, Init: true, CapAdd: []string{"CHOWN"}, Reserved: core.Limits{MemoryBytes: 128 << 20},
			Health: core.Probe{Kind: core.ProbeCommand, Test: []string{"CMD-SHELL", "test $A"}, Tries: 2, Restart: true}}
	})
	for _, s := range []string{`user: "70"`, "read_only: true", "init: true", "- apparmor:unconfined\n      - no-new-privileges:true", "cap_add:\n      - CHOWN", "mem_reservation: 128m", `test: ["CMD-SHELL", "test $$A"]`, "retries: 2", "restart: on-failure", "start_interval: 2s"} {
		if !strings.Contains(got, s) {
			t.Errorf("%q manque :\n%s", s, got)
		}
	}
	for _, s := range []string{"cap_drop", "stop_grace_period", "interval: 1m"} {
		if strings.Contains(got, s) {
			t.Errorf("%q devrait avoir disparu :\n%s", s, got)
		}
	}
	got = edited(t, project("libre", guarded), func(d *core.Draft) {
		d.Fine.Health = core.Probe{Kind: core.ProbeNone}
		d.Fine.Reserved.MemoryBytes = 32 << 20
	})
	if !strings.Contains(got, "disable: true") || !strings.Contains(got, `reservations:`) || !slices.Contains(strings.Split(got, "\n"), "      interval: 1m") {
		t.Errorf("sans vérification :\n%s", got)
	}
}
