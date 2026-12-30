package swarm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestRewriteChangesOnlyWhatWasEdited(t *testing.T) {
	two, grace := uint64(2), 20*time.Second
	live := swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: "a_site", Labels: map[string]string{labelStack: "a", labelManaged: "1"}},
		Mode:        swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &two}},
		TaskTemplate: swarm.TaskSpec{
			ForceUpdate: 7,
			ContainerSpec: &swarm.ContainerSpec{
				Image: "site:1@sha256:" + strings.Repeat("a", 64), Labels: map[string]string{labelStack: "a"},
				Env: []string{"MODE=prod", "DB_PASSWORD=tres$ecret"}, StopGracePeriod: &grace, Isolation: container.IsolationDefault,
				Privileges:  &swarm.Privileges{NoNewPrivileges: true},
				Healthcheck: &container.HealthConfig{Test: []string{"CMD-SHELL", "ping -p tres$ecret --password=x"}},
				Mounts:      []mount.Mount{{Type: mount.TypeVolume, Source: "a_data", Target: "/data", VolumeOptions: &mount.VolumeOptions{Labels: map[string]string{labelStack: "a"}}}},
				Secrets:     []*swarm.SecretReference{{SecretID: "s1", SecretName: "cle.v2", File: &swarm.SecretReferenceFileTarget{Name: "cle", UID: "0", GID: "0", Mode: 0o400}}},
			},
			Placement: &swarm.Placement{Platforms: []swarm.Platform{{OS: "linux"}}},
			Networks:  []swarm.NetworkAttachmentConfig{{Target: "n1", Aliases: []string{"site"}}},
		},
	}
	n := names{networks: map[string]string{"n1": "a_default"}, secrets: map[string]string{"s1": "cle"}}
	raw, err := stackYAML("a", []swarm.Service{{Spec: live}}, []network.Summary{}, n, true)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "ecret --password") || strings.Contains(text, "tres") || !strings.Contains(text, "no-new-privileges") {
		t.Fatalf("texte :\n%s", text)
	}
	edit := func(pairs ...string) (swarm.ServiceSpec, error) {
		next, _, err := rewrite(context.Background(), live, n, text, strings.NewReplacer(pairs...).Replace(text))
		return next, err
	}
	same, err := edit()
	if err != nil || string(jsonOf(same)) != string(jsonOf(live)) {
		t.Fatalf("un texte inchangé modifie le service : %v\n%s\n%s", err, jsonOf(live), jsonOf(same))
	}
	next, err := edit("replicas: 2", "replicas: 3", "MODE: prod", "MODE: essai", "stop_grace_period: 20s", "stop_grace_period: 5s")
	if err != nil {
		t.Fatal(err)
	}
	want := cloneSpec(live)
	three, short := uint64(3), 5*time.Second
	want.Mode.Replicated.Replicas, want.TaskTemplate.ContainerSpec.StopGracePeriod = &three, &short
	want.TaskTemplate.ContainerSpec.Env[0] = "MODE=essai"
	if !alike(want, next, names{}) || len(next.TaskTemplate.ContainerSpec.Env) != 2 {
		t.Errorf("voulu %s\nobtenu %s", jsonOf(want), jsonOf(next))
	}
	for name, pair := range map[string][]string{
		"renommé":        {"  site:\n", "  autre:\n"},
		"valeur masquée": {"DB_PASSWORD: " + masked, "AUTRE_PASSWORD: " + masked},
		"variable":       {"MODE: prod", "MODE: ${X}"},
		"illisible":      {"services:", "services: ["},
	} {
		if _, err := edit(pair...); err == nil {
			t.Errorf("%s : accepté", name)
		} else if _, ok := err.(core.Refusal); !ok {
			t.Errorf("%s : %v", name, err)
		}
	}
}
