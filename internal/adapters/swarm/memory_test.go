package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"go.yaml.in/yaml/v3"
)

type fakeDisk map[string][]byte

func (d fakeDisk) read(_ context.Context, name string) ([]byte, error) { return d[name], nil }
func (d fakeDisk) scrub(_ context.Context, stack, _ string) error {
	delete(d, stackPath(stack))
	return nil
}
func (d fakeDisk) write(_ context.Context, files map[string][]byte) error {
	for k, v := range files {
		d[k] = v
	}
	return nil
}

func site(env []string, nets ...string) swarm.ServiceSpec {
	n := uint64(1)
	s := swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "a_site", Labels: map[string]string{labelStack: "a"}}, Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &n}}}
	s.TaskTemplate.ContainerSpec = &swarm.ContainerSpec{Image: "site:1@sha256:x", Env: env}
	for _, x := range nets {
		s.TaskTemplate.Networks = append(s.TaskTemplate.Networks, swarm.NetworkAttachmentConfig{Target: x, Aliases: []string{"site"}})
	}
	return s
}

var known = names{networks: map[string]string{"id1": "a_default", "id2": "web"}}

var direct = finder{
	network: func(name string) (string, error) {
		for id, n := range known.networks {
			if n == name {
				return id, nil
			}
		}
		return "", nil
	},
}

func TestRedeploiementPuisRetour(t *testing.T) {
	disk := fakeDisk{}
	m := newMemory(disk)
	_ = m.load(t.Context())
	file := site([]string{"A=1", "MOT_DE_PASSE=azerty"}, "id1")
	mine := site([]string{"A=2", "MOT_DE_PASSE=qwerty", "B=3"}, "id1", "id2")
	m.note(record{Name: "a_site"}, facetsOf(file, known), facetsOf(mine, known))
	if err := m.save(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Relire le disque : un agent relancé doit encore tout savoir.
	m = newMemory(disk)
	if err := m.load(t.Context()); err != nil {
		t.Fatal(err)
	}
	lost := func(s swarm.ServiceSpec) []string {
		out := []string{}
		for _, l := range m.lost("swarm/a_site", func() facets { return facetsOf(s, known) }) {
			out = append(out, l.Key)
			if strings.Contains(l.Value+l.Now, "erty") {
				t.Error("une valeur sensible quitte l'agent")
			}
		}
		return out
	}
	if got := lost(mine); len(got) != 0 {
		t.Fatalf("rien n'est perdu : %v", got)
	}
	// Le fichier change aussi l'image : ce réglage-là n'appartient pas à Nexora.
	again := cloneSpec(file)
	again.TaskTemplate.ContainerSpec.Image = "site:2"
	if got := strings.Join(lost(again), " "); got != "env/A env/B env/MOT_DE_PASSE network/web" {
		t.Fatalf("perdu : %s", got)
	}
	c, _ := m.get("swarm/a_site")
	for _, k := range lost(again) {
		if err := put(&again, k, c.Changes[k].After, known, direct); err != nil {
			t.Fatal(err)
		}
	}
	if got := lost(again); len(got) != 0 || again.TaskTemplate.ContainerSpec.Image != "site:2" {
		t.Fatalf("mal remis : %v, %s", got, again.TaskTemplate.ContainerSpec.Image)
	}
}

func TestRetourAuPointDeDepart(t *testing.T) {
	m := newMemory(fakeDisk{})
	a, b := facets{"env/A": raw("1")}, facets{"env/A": raw("2")}
	m.note(record{Name: "x"}, a, b)
	m.note(record{Name: "x"}, b, a)
	if c, _ := m.get("swarm/x"); len(c.Changes) != 0 {
		t.Fatal(c.Changes)
	}
}

func TestConflit(t *testing.T) {
	m := newMemory(fakeDisk{})
	m.note(record{Name: "x"}, facets{"image": raw("s:1")}, facets{"image": raw("s:2")})
	l := m.lost("swarm/x", func() facets { return facets{"image": raw("s:3")} })
	if len(l) != 1 || !l[0].Conflict || l[0].Value != "s:2" || l[0].Now != "s:3" {
		t.Fatalf("%+v", l)
	}
}

func TestArretNeSeRetientPas(t *testing.T) {
	s := replicated(3)
	s.Spec.TaskTemplate.ContainerSpec = &swarm.ContainerSpec{}
	before := facetsOf(cloneSpec(s.Spec), names{})
	if _, err := scale(s, 0); err != nil {
		t.Fatal(err)
	}
	if string(before[keyReplicas]) != string(facetsOf(s.Spec, names{})[keyReplicas]) {
		t.Fatal("un arrêt ne change pas le nombre de répliques voulu")
	}
}

func TestStackYAML(t *testing.T) {
	s := site([]string{"PRIX=5$", "MOT_DE_PASSE=azerty"}, "id1", "id2")
	nets := []network.Summary{{Network: network.Network{Name: "a_default", Driver: "overlay", Labels: map[string]string{labelStack: "a"}}}, {Network: network.Network{Name: "web"}}}
	for _, hide := range []bool{false, true} {
		b, err := stackYAML("a", []swarm.Service{{Spec: s}}, nets, known, hide)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "azerty") == hide {
			t.Errorf("masquage %v :\n%s", hide, b)
		}
		var doc struct {
			Services map[string]struct{ Environment map[string]string }
			Networks map[string]struct{ External bool }
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Services["site"].Environment["PRIX"] != "5$$" || doc.Networks["default"].External || !doc.Networks["web"].External {
			j, _ := json.Marshal(doc)
			t.Fatal(string(j))
		}
	}
}

// Effacer un service ne doit rien en laisser, y compris dans la copie précédente.
func TestPurge(t *testing.T) {
	disk, ctx := fakeDisk{"stacks/site.yml": []byte("web")}, context.Background()
	m := newMemory(disk)
	if err := m.load(ctx); err != nil {
		t.Fatal(err)
	}
	spec := swarm.ServiceSpec{}
	for _, value := range []string{`"secrete"`, `"secrete-2"`} {
		m.note(record{Name: "site_web", Stack: "site", Spec: &spec}, facets{}, facets{"env/CLE": json.RawMessage(value)})
		if err := m.save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(string(disk[memoryBackup]), "secrete") {
		t.Fatal("le test ne prouve rien")
	}
	if err := m.purge(ctx, record{Name: "site_web", Stack: "site"}); err != nil {
		t.Fatal(err)
	}
	for name, data := range disk {
		if strings.Contains(string(data), "site_web") || strings.Contains(string(data), "secrete") || name == "stacks/site.yml" {
			t.Errorf("%s garde encore le service : %s", name, data)
		}
	}
}

func TestVersions(t *testing.T) {
	m := newMemory(fakeDisk{})
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := m.releases("a_site", "a", "site:1@sha256:x", at); len(got) != 0 || len(m.list) != 0 {
		t.Fatal("rien ne se retient avant la lecture du disque")
	}
	_ = m.load(t.Context())
	m.releases("a_site", "a", "site:1@sha256:x", at)
	m.releases("a_site", "a", "site:1@sha256:x", at.Add(time.Hour)) // une relance n'est pas une version
	got := m.releases("a_site", "a", "site:2@sha256:y", at.Add(2*time.Hour))
	if len(got) != 2 || got[0].Image != "site:2" || got[1].Digest != "sha256:x" || !got[1].At.Equal(at) {
		t.Fatalf("versions : %+v", got)
	}
	// Un réglage changé ensuite ne fait pas perdre l'historique.
	before, after := site([]string{"A=1"}), site([]string{"A=2"})
	m.note(record{Name: "a_site", Stack: "a"}, facetsOf(before, known), facetsOf(after, known))
	if got = m.releases("a_site", "a", "site:1@sha256:x", at.Add(3*time.Hour)); len(got) != 2 || got[0].Image != "site:1" {
		t.Fatalf("un retour remonte la version : %+v", got)
	}
	for i := range 20 {
		got = m.releases("a_site", "a", fmt.Sprint("site:", i+10), at)
	}
	if len(got) != releasesMax {
		t.Errorf("%d versions gardées", len(got))
	}
}
