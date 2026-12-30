package swarm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestDraftNeMontreAucuneValeurSensible(t *testing.T) {
	s := swarm.Service{Spec: swarm.ServiceSpec{TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{
		Image: "redis:8@sha256:abc", Args: []string{"redis-server", "--requirepass", "tres-secret"}, Env: []string{"DB_PASSWORD=tres-secret", "TZ=Europe/Paris"},
	}}}}
	s.Spec.Name = "nuage_cache"
	s.Spec.Labels = map[string]string{labelStack: "nuage"}
	d := draftOf(s, nil)
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "tres-secret") {
		t.Fatalf("valeur visible : %s", b)
	}
	if d.Name != "cache" || d.Stack != "nuage" || d.FullName() != "nuage_cache" || !d.CommandHidden || d.Image != "redis:8" {
		t.Errorf("%+v", d)
	}
}

func TestMergeEnvGardeLesValeursMasquees(t *testing.T) {
	old := []string{"DB_PASSWORD=a=b", "TZ=UTC", "VIEUX=1"}
	got, err := mergeEnv(old, []core.EnvVar{{Name: "TZ", Value: "Europe/Paris"}, {Name: "DB_PASSWORD", Hidden: true}})
	if err != nil || !slices.Equal(got, []string{"TZ=Europe/Paris", "DB_PASSWORD=a=b"}) {
		t.Fatal(got, err)
	}
	if _, err := mergeEnv(old, []core.EnvVar{{Name: "AUTRE_PASSWORD", Hidden: true}}); err == nil {
		t.Error("une variable masquée inconnue doit être refusée, pas enregistrée vide")
	}
}

func TestMergeMountsGardeLesOptions(t *testing.T) {
	old := []mount.Mount{{Type: "volume", Source: "donnees", Target: "/d", VolumeOptions: &mount.VolumeOptions{NoCopy: true}}}
	got := mergeMounts(old, []core.Mount{{Type: "volume", Source: "donnees", Target: "/d", ReadOnly: true}, {Type: "bind", Source: "/srv", Target: "/s"}}, "nuage")
	if len(got) != 2 || !got[0].VolumeOptions.NoCopy || !got[0].ReadOnly || got[1].VolumeOptions != nil {
		t.Errorf("%+v", got)
	}
}
