package composefile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

const sample = `# Mon site
x-commun: &commun
  restart: unless-stopped

services:
  # Le site
  web:
    <<: *commun
    image: nginx:1.27   # ne pas monter
    ports:
      # public
      - "8080:80"
      - 127.0.0.1:9000:9000
      - target: 53
        published: "5353"
        protocol: udp
    environment:
      MODE: production # important
      DB_PASSWORD: "ab$$cd"
      URL: ${ADRESSE}
      VIDE:
    volumes:
    - donnees:/data
    - ./conf:/etc/nginx:ro,z
    - $DOSSIER:/x

    healthcheck:
      test: ["CMD", "true"]

  base:
    image: "postgres:${PG}"
    env_file: .env
    environment:
      - POSTGRES_PASSWORD=tressecret
      - TZ=Europe/Paris
    mem_limit: 512m
    command: postgres -c 'shared_buffers=1GB'
volumes:
  donnees:
  externe: {name: vrai_nom}
`

func project(service, text string) Project {
	return Project{Name: "site", Service: service, Dir: "/srv/site", Files: []core.SourceFile{{Path: "/srv/site/compose.yml", Text: text}}}
}

func edited(t *testing.T, p Project, change func(d *core.Draft)) string {
	t.Helper()
	d, err := p.Draft()
	if err != nil {
		t.Fatal(err)
	}
	change(&d)
	_, out, err := p.Edit(d, []string{"deja_la"})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDraft(t *testing.T) {
	d, err := project("web", sample).Draft()
	if err != nil {
		t.Fatal(err)
	}
	if want := []core.DraftPort{{Target: 80, Published: 8080, Protocol: "tcp", Mode: "ingress"}, {Target: 53, Published: 5353, Protocol: "udp", Mode: "ingress"}}; !slices.Equal(d.Ports, want) {
		t.Errorf("ports : %v", d.Ports)
	}
	if want := []core.EnvVar{{Name: "MODE", Value: "production"}, {Name: "DB_PASSWORD", Hidden: true}, {Name: "URL", Value: "${ADRESSE}"}, {Name: "VIDE"}}; !slices.Equal(d.Env, want) {
		t.Errorf("variables : %v", d.Env)
	}
	if want := []core.Mount{{Type: "volume", Source: "site_donnees", Target: "/data"}, {Type: "bind", Source: "/srv/site/conf", Target: "/etc/nginx", ReadOnly: true}}; !slices.Equal(d.Mounts, want) {
		t.Errorf("volumes : %v", d.Mounts)
	}
	if len(d.File.Kept) != 2 || d.File.FixedImage {
		t.Errorf("note : %+v", d.File)
	}
	b, err := project("base", sample).Draft()
	if err != nil {
		t.Fatal(err)
	}
	if !b.File.FixedImage || b.Limits.MemoryBytes != 512<<20 || !slices.Equal(b.Command, []string{"postgres", "-c", "shared_buffers=1GB"}) {
		t.Errorf("base : %+v", b)
	}
}

func TestEditTouchesOnlyItsLines(t *testing.T) {
	cases := []struct {
		name, service string
		change        func(*core.Draft)
		swap          []string // avant, après
	}{
		{"rien", "web", func(*core.Draft) {}, nil},
		{"image", "web", func(d *core.Draft) { d.Image = "nginx:1.28" }, []string{"nginx:1.27   # ne pas monter", "nginx:1.28 # ne pas monter"}},
		{"port", "web", func(d *core.Draft) { d.Ports[0].Published = 8081 }, []string{`"8080:80"`, `"8081:80"`}},
		{"port long", "web", func(d *core.Draft) { d.Ports[1].Published = 54 }, []string{`published: "5353"`, `published: "54"`}},
		{"variable", "web", func(d *core.Draft) { d.Env[0].Value = "essai" }, []string{"MODE: production", "MODE: essai"}},
		{"secret", "web", func(d *core.Draft) { d.Env[1] = core.EnvVar{Name: "DB_PASSWORD", Value: "x${y}$z"} }, []string{`"ab$$cd"`, `"x$${y}$$z"`}},
		{"liste", "base", func(d *core.Draft) { d.Env[1].Value = "UTC" }, []string{"TZ=Europe/Paris", "TZ=UTC"}},
		{"liste, ajout", "base", func(d *core.Draft) { d.Env = append(d.Env, core.EnvVar{Name: "A", Value: "1"}) }, []string{"- TZ=Europe/Paris\n", "- TZ=Europe/Paris\n      - A=1\n"}},
		{"mémoire courte", "base", func(d *core.Draft) { d.Limits.MemoryBytes = 1 << 30 }, []string{"mem_limit: 512m", "mem_limit: 1g"}},
		{"commande", "base", func(d *core.Draft) { d.Command = []string{"postgres", "$1"} }, []string{"command: postgres -c 'shared_buffers=1GB'", `command: ["postgres", "$$1"]`}},
		{"processeur", "web", func(d *core.Draft) { d.Limits.CPUs = 0.5 }, []string{"      test: [\"CMD\", \"true\"]\n", "      test: [\"CMD\", \"true\"]\n    deploy:\n      resources:\n        limits:\n          cpus: \"0.5\"\n"}},
	}
	for _, c := range cases {
		got := edited(t, project(c.service, sample), c.change)
		want := sample
		if c.swap != nil {
			want = strings.Replace(sample, c.swap[0], c.swap[1], 1)
		}
		if got != want {
			t.Errorf("%s :\n%s", c.name, got)
		}
	}
}

func TestEditVolumes(t *testing.T) {
	got := edited(t, project("web", sample), func(d *core.Draft) {
		d.Mounts[1].ReadOnly = false
		d.Mounts = append(d.Mounts,
			core.Mount{Type: "volume", Source: "vrai_nom", Target: "/a"},
			core.Mount{Type: "volume", Source: "deja_la", Target: "/b"},
			core.Mount{Type: "volume", Source: "neuf", Target: "/c", ReadOnly: true})
	})
	for _, s := range []string{"- ./conf:/etc/nginx:z\n", "- externe:/a\n", "- deja_la:/b\n", "- neuf:/c:ro\n", "- $DOSSIER:/x\n", "\n  deja_la:\n", "\n  neuf:\n", "external: true"} {
		if !strings.Contains(got, s) {
			t.Errorf("%q manque :\n%s", s, got)
		}
	}
	// Sans bloc « volumes », il est créé à la fin.
	got = edited(t, project("a", "services:\n  a:\n    image: x:1"), func(d *core.Draft) {
		d.Mounts = append(d.Mounts, core.Mount{Type: "volume", Source: "neuf", Target: "/c"})
	})
	if got != "services:\n  a:\n    image: x:1\n    volumes:\n      - neuf:/c\n\nvolumes:\n  neuf:\n" {
		t.Errorf("bloc créé :\n%s", got)
	}
}

func TestEditRemoves(t *testing.T) {
	got := edited(t, project("base", sample), func(d *core.Draft) { d.Env, d.Limits.MemoryBytes, d.Command = nil, 0, nil })
	for _, s := range []string{"tressecret", "mem_limit", "command:", "null"} {
		if strings.Contains(got, s) {
			t.Errorf("%q reste :\n%s", s, got)
		}
	}
	crlf := strings.ReplaceAll(sample, "\n", "\r\n")
	if got := edited(t, project("web", crlf), func(d *core.Draft) { d.Image = "nginx:2" }); strings.Count(got, "\n") != strings.Count(got, "\r\n") {
		t.Error("fins de ligne mélangées")
	}
}

func TestEditRefuses(t *testing.T) {
	refused := func(name string, p Project, change func(*core.Draft)) {
		t.Helper()
		d, err := p.Draft()
		if err == nil {
			change(&d)
			_, _, err = p.Edit(d, nil)
		}
		if err == nil {
			t.Errorf("%s : accepté", name)
		}
	}
	none := func(*core.Draft) {}
	refused("extends", project("a", "services:\n  a:\n    extends: {service: b}\n  b: {image: x}\n"), none)
	refused("absent", project("a", "services:\n  b:\n    image: x\n"), none)
	refused("une ligne", project("a", "services:\n  a: {image: x}\n"), none)
	two := project("a", "services:\n  a:\n    image: x\n")
	two.Files = append(two.Files, two.Files[0])
	refused("deux fichiers", two, none)
	refused("version ancienne", project("web", sample), func(d *core.Draft) { d.Version++ })
	refused("image variable", project("base", sample), func(d *core.Draft) { d.Image = "x" })
	refused("valeur inconnue", project("web", sample), func(d *core.Draft) { d.Env[0].Hidden = true })
	shared := "x: &e\n  A: b\nservices:\n  a:\n    image: x\n    environment: *e\n  c:\n    image: x\n    environment: &f\n      A: b\n  d:\n    image: x\n    environment: *f\n"
	refused("bloc partagé", project("a", shared), func(d *core.Draft) { d.Env[0].Value = "c" })
	refused("bloc repris ailleurs", project("c", shared), func(d *core.Draft) { d.Env[0].Value = "c" })
}

func TestDiffHidesSecrets(t *testing.T) {
	now := edited(t, project("web", sample), func(d *core.Draft) {
		d.Env[1] = core.EnvVar{Name: "DB_PASSWORD", Value: "nouveaumotdepasse"}
		d.Env = append(d.Env, core.EnvVar{Name: "API_KEY", Value: "ligne1\nligne2"})
	})
	var all strings.Builder
	kinds := map[string]int{}
	for _, l := range Diff(sample, now) {
		all.WriteString(l.Text + "\n")
		kinds[l.Kind]++
	}
	for _, s := range []string{"ab$$cd", "nouveaumotdepasse", "ligne1", "ligne2"} {
		if strings.Contains(all.String(), s) {
			t.Errorf("%q est lisible :\n%s", s, all.String())
		}
	}
	if kinds["old"] != 1 || kinds["new"] < 2 || !strings.Contains(all.String(), "MODE: production") {
		t.Errorf("aperçu : %v\n%s", kinds, all.String())
	}
	command := "services:\n  a:\n    image: x\n    command:\n      - --token\n      - abcdef\n    ports: [\"1:1\"]\n"
	for _, l := range Diff(command, strings.Replace(command, `"1:1"`, `"2:1"`, 1)) {
		if strings.Contains(l.Text, "abcdef") {
			t.Error("la commande est lisible")
		}
	}
	if len(Diff(sample, sample)) != 0 {
		t.Error("un fichier identique ne montre rien")
	}
}

func TestReplaceKeepsRights(t *testing.T) {
	p := filepath.Join(t.TempDir(), "compose.yml")
	if err := os.WriteFile(p, []byte("a"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := replace(WriteOrder{Path: p, Old: "autre", New: "b"}); err == nil {
		t.Error("un fichier changé entre-temps est écrasé")
	}
	if err := replace(WriteOrder{Path: p, Old: "a", New: "b"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	info, _ := os.Stat(p)
	files, _ := os.ReadDir(filepath.Dir(p))
	if string(b) != "b" || info.Mode().Perm() != 0o640 || len(files) != 1 {
		t.Errorf("%s %v %d", b, info.Mode(), len(files))
	}
}
