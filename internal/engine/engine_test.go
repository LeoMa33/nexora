package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const known = `docker-ce:
  Installed: 5:29.1.0-1~ubuntu.24.04~noble
  Candidate: 5:29.2.0-1~ubuntu.24.04~noble
  Version table:
     5:29.2.0-1~ubuntu.24.04~noble 500
        500 https://download.docker.com/linux/ubuntu noble/stable amd64 Packages
 *** 5:29.1.0-1~ubuntu.24.04~noble 500
        500 https://download.docker.com/linux/ubuntu noble/stable amd64 Packages
        100 /var/lib/dpkg/status
containerd.io:
  Installed: 2.2.0-1
  Candidate: 2.2.1-1
  Version table:
     2.2.1-1 500
        500 https://download.docker.com/linux/ubuntu noble/stable amd64 Packages
 *** 2.2.0-1 100
        100 /var/lib/dpkg/status
docker-buildx-plugin:
  Installed: (none)
  Candidate: 0.30.1-1
  Version table:
     0.30.1-1 500
        500 https://download.docker.com/linux/ubuntu noble/stable amd64 Packages
`

func TestPolicies(t *testing.T) {
	p := policies(known)
	if x := p["docker-ce"]; x.installed != "5:29.1.0-1~ubuntu.24.04~noble" || x.candidate != "5:29.2.0-1~ubuntu.24.04~noble" || !x.kept {
		t.Errorf("docker-ce : %+v", x)
	}
	if x := p["containerd.io"]; x.kept {
		t.Error("une version connue du seul dpkg n'est plus distribuée")
	}
	if p["docker-buildx-plugin"].installed != "" {
		t.Error("un paquet absent passe pour installé")
	}
	if v := readable("5:29.1.0-1~ubuntu.24.04~noble"); v != "29.1.0" {
		t.Errorf("version %s", v)
	}
}

// fake est un serveur d'essai. answers donne la sortie par début de commande.
func fake(t *testing.T, answers map[string]string) (*host, *[]string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"usr/bin", "run/systemd/system", lists} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/bin/apt-get"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	ran := &[]string{}
	return &host{root: root, now: time.Now, run: func(_ context.Context, _ io.Reader, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		*ran = append(*ran, line)
		for start, out := range answers {
			if strings.HasPrefix(line, start) {
				if out == "échec" {
					return nil, errors.New("échec")
				}
				return []byte(out), nil
			}
		}
		return nil, nil
	}}, ran
}

func TestSite(t *testing.T) {
	h, _ := fake(t, map[string]string{"apt-cache policy": known, "apt-get -s dist-upgrade": "Inst a [1] (2 Ubuntu:24.04/noble-security)\nInst b [1] (2 x)\nConf a\n"})
	s, err := h.site(t.Context(), false)
	if err != nil || s.Installed != "29.1.0" || s.Offer != "29.2.0" || len(s.Packages) != 2 || s.Returnable || len(s.Blocks) != 0 {
		t.Fatalf("%+v, %v", s, err)
	}
	if s.Updates != 2 || s.Security != 1 {
		t.Errorf("système : %d dont %d", s.Updates, s.Security)
	}

	h, _ = fake(t, map[string]string{"apt-cache policy": known, "apt-mark showhold": "docker-ce\n"})
	if s, _ = h.site(t.Context(), false); len(s.Blocks) != 1 || !strings.Contains(s.Blocks[0], "figé") {
		t.Errorf("paquet figé : %q", s.Blocks)
	}
	h, _ = fake(t, map[string]string{"apt-cache policy": known, "apt-get -s install": "Remv kubelet [1]\n"})
	if s, _ = h.site(t.Context(), false); len(s.Blocks) != 1 || !strings.Contains(s.Blocks[0], "kubelet") {
		t.Errorf("paquet retiré : %q", s.Blocks)
	}
}

func TestStart(t *testing.T) {
	launched := func(ran []string) bool {
		for _, r := range ran {
			if strings.HasPrefix(r, "systemd-run") {
				return true
			}
		}
		return false
	}
	h, ran := fake(t, map[string]string{"apt-cache policy": known})
	s, _ := h.site(t.Context(), false)
	var refusal core.Refusal
	if err := h.start(t.Context(), Order{Packages: s.Packages[:1]}); !errors.As(err, &refusal) || launched(*ran) {
		t.Fatalf("une offre différente de celle confirmée est partie : %v", err)
	}
	if err := h.start(t.Context(), Order{Packages: s.Packages, Containers: []string{"abc; reboot"}}); err == nil || launched(*ran) {
		t.Fatal("un conteneur douteux est accepté")
	}
	if err := h.start(t.Context(), Order{Packages: s.Packages, Before: []string{"site"}}); err != nil || !launched(*ran) {
		t.Fatalf("rien n'est parti : %v", err)
	}
	if err := h.start(t.Context(), Order{Packages: s.Packages}); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "en cours") {
		t.Fatalf("deux mises à jour à la fois : %v", err)
	}

	h, ran = fake(t, map[string]string{"apt-cache policy": known, "apt-get -y": "échec"})
	if err := h.start(t.Context(), Order{Packages: s.Packages}); !errors.As(err, &refusal) || launched(*ran) {
		t.Fatalf("un téléchargement manqué ne doit rien lancer : %v", err)
	}
}

func TestInterrupted(t *testing.T) {
	h, _ := fake(t, map[string]string{"systemctl is-active": "échec"})
	_ = os.MkdirAll(h.path(Dir), 0o755)
	_ = os.WriteFile(h.path(Dir, "ordre.json"), []byte(`{"from":"1","to":"2","before":null}`), 0o600)
	_ = os.WriteFile(h.path(Dir, "etat"), []byte("running\n"), 0o600)
	if r := h.last(t.Context()); r == nil || r.State != core.EngineFailed || r.Problem == "" || r.Before == nil {
		t.Fatalf("%+v", r)
	}
}
