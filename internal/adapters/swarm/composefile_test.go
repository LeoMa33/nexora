package swarm

import (
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

const composeText = `
services:
  web:
    image: site:${VERSION}
    container_name: web
    restart: unless-stopped
    ports: ["127.0.0.1:8080:80", "443:443"]
    volumes: ["./data:/data", "cache:/cache"]
    environment:
      PRIX: 5$$
      NIVEAU: ${NIVEAU:-info}
    secrets: [cle]
    depends_on: [db]
    cpus: 0.1
    mem_limit: 256m
    networks: [default, proxy]
  db:
    image: postgres:18
    env_file: .env.db
networks:
  proxy: {external: true}
volumes:
  cache:
secrets:
  cle: {file: ./cle.txt}
`

func TestParseStackDemandeCeQuiManque(t *testing.T) {
	p, err := parseStack(t.Context(), core.ImportOrder{Stack: "Site", Text: composeText})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, n := range p.needs {
		keys = append(keys, n.Key)
	}
	slices.Sort(keys)
	if got := strings.Join(keys, " "); got != "envfile/.env.db folder/projet variable/VERSION" {
		t.Fatal(got)
	}
}

func TestParseStack(t *testing.T) {
	p, err := parseStack(t.Context(), core.ImportOrder{Stack: "Site", Text: composeText, Env: "VERSION=2", Folder: "/srv/site", Values: map[string]string{"envfile/.env.db": "A=1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.needs)+len(p.refused) > 0 {
		t.Fatal(p.needs, p.refused)
	}
	db, web := p.specs[0], p.specs[1]
	f := facetsOf(web, names{})
	for key, want := range map[string]string{
		"image": `"site:2"`, "env/PRIX": `"5$"`, "env/NIVEAU": `"info"`, "limits": `{"cpus":0.1,"memoryBytes":268435456}`,
		"network/Site_default": `["web"]`, "network/proxy": `["web"]`, "port/443/tcp/443": `"ingress"`,
	} {
		if string(f[key]) != want {
			t.Errorf("%s : %s", key, f[key])
		}
	}
	// Un port réservé au serveur ne doit jamais s'ouvrir à Internet.
	if len(web.EndpointSpec.Ports) != 1 {
		t.Error("le port local est publié")
	}
	m := web.TaskTemplate.ContainerSpec.Mounts
	if m[0].Source != "/srv/site/data" || m[1].Source != "Site_cache" {
		t.Errorf("%+v", m)
	}
	if web.TaskTemplate.ContainerSpec.Secrets[0].SecretName != "Site_cle" || p.secrets[0].content != "" {
		t.Errorf("%+v", p.secrets)
	}
	if e := db.TaskTemplate.ContainerSpec.Env; len(e) != 1 || e[0] != "A=1" {
		t.Error(e)
	}
	if n := strings.Join(p.notes["web"], " "); !strings.Contains(n, "reste fermé") || !strings.Contains(n, "nom de conteneur") {
		t.Error(n)
	}
}

func TestParseStackRefuse(t *testing.T) {
	for _, text := range []string{"a: [", "x: 1", "services:\n  a:\n    imag: x"} {
		if _, err := parseStack(t.Context(), core.ImportOrder{Stack: "a", Text: text}); err == nil {
			t.Errorf("accepté : %s", text)
		}
	}
}

func TestAlikeIgnoresEmptyValuesAndIdentifiers(t *testing.T) {
	n := names{networks: map[string]string{"id1": "web"}}
	old := swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "a", Env: []string{}}, Networks: []swarm.NetworkAttachmentConfig{{Target: "id1"}}}
	now := swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "a"}, Networks: []swarm.NetworkAttachmentConfig{{Target: "web"}}, Placement: &swarm.Placement{}}
	if !alike(old, now, n) {
		t.Fatal("deux services identiques sont vus comme différents")
	}
	now.ContainerSpec.Image = "b"
	if alike(old, now, n) {
		t.Fatal("un changement d'image n'est pas vu")
	}
}

func TestAlignKeepsTheOrderOfTheRunningService(t *testing.T) {
	old := swarm.ServiceSpec{TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Env: []string{"B=1", "A=1"}}}}
	spec := swarm.ServiceSpec{TaskTemplate: swarm.TaskSpec{
		ContainerSpec: &swarm.ContainerSpec{Env: []string{"A=1", "B=1", "C=1"}},
		RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionAny},
	}}
	align(&spec, old, names{})
	if got := strings.Join(spec.TaskTemplate.ContainerSpec.Env, " "); got != "B=1 A=1 C=1" || spec.TaskTemplate.RestartPolicy != nil {
		t.Fatalf("%s, %+v", got, spec.TaskTemplate.RestartPolicy)
	}
}
