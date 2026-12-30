// Package engine met Docker à jour sur un serveur, avec les paquets de sa
// distribution. Il tourne dans un conteneur jetable, puis confie la suite à
// systemd : Nexora s'arrête en même temps que Docker.
package engine

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/hostrun"
)

const (
	// Dir garde la dernière mise à jour et de quoi revenir en arrière.
	Dir    = "/var/lib/nexora/save/docker"
	unit   = "nexora-docker.service"
	lists  = "/var/lib/apt/lists"
	stale  = 24 * time.Hour
	script = "maj.sh"
)

//go:embed maj.sh
var program []byte

// Les paquets de Docker, puis ceux des distributions. Le premier donne la version.
var families = [][]string{
	{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin", "docker-ce-rootless-extras", "docker-model-plugin"},
	{"docker.io", "docker-cli", "containerd", "runc", "docker-buildx", "docker-compose-v2"},
}

type Order struct {
	Fresh      bool                 `json:"fresh"`
	Packages   []core.EnginePackage `json:"packages"`
	Before     []string             `json:"before"`
	Containers []string             `json:"containers"` // à relancer après
	Swarm      bool                 `json:"swarm"`
}

type Answer struct {
	Refused string          `json:"refused,omitempty"`
	Site    core.EngineSite `json:"site"`
}

type host struct {
	root string
	run  hostrun.Run
	now  func() time.Time
}

func (h *host) path(p ...string) string { return filepath.Join(append([]string{h.root}, p...)...) }

func (h *host) has(p string) bool {
	_, err := os.Stat(h.path(p))
	return err == nil
}

// Serve exécute une action et écrit sa réponse.
func Serve(ctx context.Context, action string, in io.Reader, out io.Writer) error {
	var o Order
	if err := json.NewDecoder(in).Decode(&o); err != nil {
		return err
	}
	h := &host{root: hostrun.Root, run: hostrun.Enter, now: time.Now}
	var a Answer
	var err error
	switch action {
	case "site":
		a.Site, err = h.site(ctx, o.Fresh)
	case "start":
		err = h.start(ctx, o)
	default:
		err = errors.New("action inconnue")
	}
	var refusal core.Refusal
	if errors.As(err, &refusal) {
		a.Refused, err = refusal.Error(), nil
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

// policy est ce qu'apt sait d'un paquet.
type policy struct {
	installed, candidate string
	kept                 bool // la version installée est encore distribuée
}

// policies lit la réponse d'« apt-cache policy ».
func policies(text string) map[string]policy {
	out := map[string]policy{}
	var name string
	var here bool // dans la version installée
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		field := strings.TrimSpace(line)
		p := out[name]
		switch {
		case line == "":
			continue
		case line[0] != ' ':
			name, here = strings.TrimSuffix(line, ":"), false
			continue
		case strings.HasPrefix(field, "Installed: "):
			p.installed = strings.TrimPrefix(field, "Installed: ")
		case strings.HasPrefix(field, "Candidate: "):
			p.candidate = strings.TrimPrefix(field, "Candidate: ")
		case strings.HasPrefix(line, " *** "):
			here = true
		case strings.HasPrefix(line, "     ") && !strings.HasPrefix(line, "      "):
			here = false
		case here && len(strings.Fields(field)) > 2: // « 500 https://… », et non le fichier de dpkg
			p.kept = true
		}
		if p.installed == "(none)" {
			p.installed = ""
		}
		out[name] = p
	}
	return out
}

// readable raccourcit la version d'un paquet : « 5:29.1.0-1~ubuntu » donne 29.1.0.
func readable(v string) string {
	if _, after, ok := strings.Cut(v, ":"); ok {
		v = after
	}
	v, _, _ = strings.Cut(v, "-")
	return v
}

func (h *host) site(ctx context.Context, fresh bool) (core.EngineSite, error) {
	s := core.EngineSite{Packages: []core.EnginePackage{}, Blocks: []string{}, Alone: []string{}}
	s.Last = h.last(ctx)
	if !h.has("/usr/bin/apt-get") {
		s.Blocks = append(s.Blocks, "Nexora ne sait mettre Docker à jour que sur Debian et Ubuntu. Sur ce système, passez par son gestionnaire de paquets.")
		return s, nil
	}
	if !h.has("/run/systemd/system") {
		s.Blocks = append(s.Blocks, "Ce serveur n'utilise pas systemd, dont Nexora a besoin pour suivre la mise à jour pendant que Docker est arrêté.")
		return s, nil
	}
	running := s.Last != nil && s.Last.State == core.EngineRunning
	if info, err := os.Stat(h.path(lists)); !running && (fresh || err != nil || h.now().Sub(info.ModTime()) > stale) {
		if _, err := h.run(ctx, nil, "apt-get", "-o", "DPkg::Lock::Timeout=60", "-o", "APT::Update::Error-Mode=any", "update", "-q"); err != nil {
			if fresh {
				return s, core.Refusal("Les dépôts de paquets ne répondent pas tous : " + err.Error())
			}
		} else {
			// apt ne touche pas ce dossier quand rien n'a changé.
			_ = os.Chtimes(h.path(lists), h.now(), h.now())
		}
	}
	if info, err := os.Stat(h.path(lists)); err == nil {
		s.Checked = info.ModTime()
	}
	if err := h.offers(ctx, &s); err != nil {
		return s, err
	}
	s.Updates, s.Security = h.pending(ctx)
	s.Reboot = h.has("/run/reboot-required")
	return s, nil
}

// offers compare les paquets de Docker à ce que proposent les dépôts.
func (h *host) offers(ctx context.Context, s *core.EngineSite) error {
	out, err := h.run(ctx, nil, append([]string{"apt-cache", "policy"}, slices.Concat(families...)...)...)
	if err != nil {
		return err
	}
	known := policies(string(out))
	i := slices.IndexFunc(families, func(f []string) bool { return known[f[0]].installed != "" })
	if i < 0 {
		s.Blocks = append(s.Blocks, "Docker n'a pas été installé avec les paquets du système (snap, par exemple). Mettez-le à jour comme vous l'avez installé.")
		return nil
	}
	s.Installed, s.Returnable = readable(known[families[i][0]].installed), true
	for _, name := range families[i] {
		p := known[name]
		if p.installed == "" || p.candidate == p.installed {
			continue
		}
		if _, err := h.run(ctx, nil, "dpkg", "--compare-versions", p.candidate, "gt", p.installed); err != nil {
			continue
		}
		s.Packages = append(s.Packages, core.EnginePackage{Name: name, From: p.installed, To: p.candidate})
		s.Returnable = s.Returnable && p.kept
		if name == families[i][0] {
			s.Offer = readable(p.candidate)
		}
	}
	if len(s.Packages) == 0 {
		s.Returnable = false
		return nil
	}
	held, err := h.run(ctx, nil, "apt-mark", "showhold")
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(string(held)) {
		if slices.ContainsFunc(s.Packages, func(p core.EnginePackage) bool { return p.Name == name }) {
			s.Blocks = append(s.Blocks, fmt.Sprintf("Le paquet %s est figé sur ce serveur. Pour le libérer : sudo apt-mark unhold %s", name, name))
		}
	}
	if len(s.Blocks) > 0 {
		return nil
	}
	plan, err := h.run(ctx, nil, append([]string{"apt-get", "-s", "install", "--only-upgrade"}, wanted(s.Packages)...)...)
	if err != nil {
		s.Blocks = append(s.Blocks, "apt refuse cette mise à jour : "+err.Error())
		return nil
	}
	for line := range strings.Lines(string(plan)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "Remv" {
			s.Blocks = append(s.Blocks, "Cette mise à jour retirerait le paquet "+f[1]+". Faites-la à la main pour choisir.")
		}
	}
	return nil
}

func wanted(list []core.EnginePackage) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name+"="+p.To)
	}
	return out
}

// pending compte les mises à jour du système, à titre d'information.
func (h *host) pending(ctx context.Context) (all, security int) {
	out, err := h.run(ctx, nil, "apt-get", "-s", "dist-upgrade")
	if err != nil {
		return 0, 0
	}
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "Inst ") {
			all++
			if strings.Contains(strings.ToLower(line), "-security") {
				security++
			}
		}
	}
	return all, security
}

// last relit la dernière mise à jour lancée.
func (h *host) last(ctx context.Context) *core.EngineRun {
	data, err := os.ReadFile(h.path(Dir, "ordre.json"))
	if err != nil {
		return nil
	}
	r := core.EngineRun{Before: []string{}, Missing: []string{}}
	if json.Unmarshal(data, &r) != nil {
		return nil
	}
	state, _ := os.ReadFile(h.path(Dir, "etat"))
	r.State = core.EngineRunState(strings.TrimSpace(string(state)))
	if r.Before == nil {
		r.Before = []string{}
	}
	r.Missing = []string{}
	if r.State == core.EngineRunning {
		if _, err := h.run(ctx, nil, "systemctl", "is-active", "-q", unit); err != nil {
			// L'état a pu être écrit entre la lecture et la question.
			state, _ = os.ReadFile(h.path(Dir, "etat"))
			if r.State = core.EngineRunState(strings.TrimSpace(string(state))); r.State == core.EngineRunning {
				r.State, r.Problem = core.EngineFailed, "La mise à jour a été interrompue avant la fin."
			}
		}
	}
	if r.Problem == "" && (r.State == core.EngineReverted || r.State == core.EngineFailed) {
		text, _ := os.ReadFile(h.path(Dir, "journal.txt"))
		r.Problem = reasonIn(string(text))
	}
	return &r
}

var errorLine = regexp.MustCompile(`(?i)^(E:|dpkg: error|Job for docker|.*\berror\b)`)

// reasonIn cherche dans le journal la première ligne qui explique l'échec.
func reasonIn(text string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); errorLine.MatchString(line) {
			return line[:min(len(line), 300)]
		}
	}
	return ""
}

var (
	safeName    = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*$`)
	safeVersion = regexp.MustCompile(`^[A-Za-z0-9.+:~-]+$`)
	safeBox     = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
)

// start télécharge tout pendant que Docker tourne encore, puis lance la suite.
func (h *host) start(ctx context.Context, o Order) error {
	s, err := h.site(ctx, false)
	switch {
	case err != nil:
		return err
	case s.Last != nil && s.Last.State == core.EngineRunning:
		return core.Refusal("Une mise à jour de Docker est déjà en cours.")
	case len(s.Blocks) > 0:
		return core.Refusal(s.Blocks[0])
	case len(s.Packages) == 0:
		return core.Refusal("Docker est déjà à jour.")
	case !slices.Equal(s.Packages, o.Packages):
		return core.Refusal("Une autre version est sortie entre-temps. Rouvrez cette fenêtre pour la lire avant de confirmer.")
	}
	for _, p := range s.Packages {
		if !safeName.MatchString(p.Name) || !safeVersion.MatchString(p.From) || !safeVersion.MatchString(p.To) {
			return fmt.Errorf("paquet inattendu : %q", p)
		}
	}
	if slices.ContainsFunc(o.Containers, func(c string) bool { return !safeBox.MatchString(c) }) {
		return errors.New("conteneur inattendu")
	}
	if err := os.RemoveAll(h.path(Dir)); err != nil {
		return err
	}
	if err := os.MkdirAll(h.path(Dir, "avant"), 0o755); err != nil {
		return err
	}
	get := append([]string{"apt-get", "-y", "-o", "DPkg::Lock::Timeout=60", "install", "--download-only", "--only-upgrade"}, wanted(s.Packages)...)
	if _, err := h.run(ctx, nil, get...); err != nil {
		return core.Refusal("Le téléchargement a échoué, rien n'a changé : " + err.Error())
	}
	if s.Returnable {
		old := []string{"sh", "-c", `cd "$0" && apt-get download "$@"`, filepath.Join(Dir, "avant")}
		for _, p := range s.Packages {
			old = append(old, p.Name+"="+p.From)
		}
		if _, err := h.run(ctx, nil, old...); err != nil {
			return core.Refusal("L'ancienne version n'a pas pu être gardée de côté, rien n'a changé : " + err.Error())
		}
	}
	order, err := json.Marshal(core.EngineRun{State: core.EngineRunning, From: s.Installed, To: cmp.Or(s.Offer, s.Installed), At: h.now().UTC(), Before: o.Before, Missing: []string{}})
	if err != nil {
		return err
	}
	files := map[string]string{
		"ordre.json": string(order), "etat": string(core.EngineRunning) + "\n", script: string(program),
		"paquets": strings.Join(wanted(s.Packages), "\n") + "\n", "conteneurs": strings.Join(o.Containers, "\n"),
	}
	if o.Swarm {
		files["swarm"] = ""
	}
	for name, text := range files {
		if err := os.WriteFile(h.path(Dir, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	journal := filepath.Join(Dir, "journal.txt")
	_, err = h.run(ctx, nil, "systemd-run", "--unit="+unit, "--collect", "--description=Mise à jour de Docker par Nexora",
		"--property=RuntimeMaxSec=1800", "--property=StandardOutput=append:"+journal, "--property=StandardError=append:"+journal,
		"/bin/sh", filepath.Join(Dir, script))
	return err
}
