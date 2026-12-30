package core

import (
	"cmp"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Fine regroupe les réglages que l'on touche rarement.
type Fine struct {
	// Reserved est mis de côté pour le service, même s'il ne s'en sert pas.
	Reserved Limits `json:"reserved"`
	Health   Probe  `json:"health"`
	// User est le compte qui lance le programme. Vide, c'est celui de l'image.
	User string `json:"user" maxLength:"100"`
	// ReadOnly empêche d'écrire ailleurs que dans les volumes.
	ReadOnly bool `json:"readOnly"`
	// NoNewPrivileges empêche un programme d'obtenir plus de droits qu'au lancement.
	NoNewPrivileges bool `json:"noNewPrivileges"`
	// DropAll retire les droits système, CapAdd en redonne certains.
	DropAll bool     `json:"dropAll"`
	CapAdd  []string `json:"capAdd" maxItems:"50"`
	// Init arrête proprement les programmes que le service laisse derrière lui.
	Init bool `json:"init"`
	// Relaunch dit quand relancer le programme qui s'arrête. Kubernetes le fait toujours.
	Relaunch string `json:"relaunch" enum:"always,failure,never"`
	// Grace est le délai laissé au service pour s'arrêter, en secondes. Zéro
	// garde celui de l'orchestrateur.
	Grace int `json:"grace" minimum:"0" maximum:"3600"`
}

const RelaunchAlways, RelaunchFailure, RelaunchNever = "always", "failure", "never"

// Les façons de vérifier un service. Kept est une vérification que Nexora
// n'affiche pas et garde telle quelle.
const (
	ProbeAuto, ProbeNone, ProbeCommand = "auto", "none", "command"
	ProbeHTTP, ProbeTCP, ProbeKept     = "http", "tcp", "kept"
)

// Probe est la vérification de santé. Les durées sont en secondes, et zéro
// garde la valeur habituelle de l'orchestrateur.
type Probe struct {
	// Kind vaut auto pour garder celle de l'image.
	Kind string `json:"kind" enum:"auto,none,command,http,tcp,kept"`
	// Test a la forme de Docker : CMD ou CMD-SHELL, puis la commande.
	Test  []string `json:"test" maxItems:"100"`
	Path  string   `json:"path" maxLength:"400"`
	Port  int      `json:"port" minimum:"0" maximum:"65535"`
	Every int      `json:"every" minimum:"0" maximum:"86400"`
	Wait  int      `json:"wait" minimum:"0" maximum:"3600"`
	Start int      `json:"start" minimum:"0" maximum:"86400"`
	Tries int      `json:"tries" minimum:"0" maximum:"100"`
	// Restart relance le service quand la vérification échoue. Docker le fait toujours.
	Restart bool `json:"restart"`
}

var (
	account    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*(:[a-zA-Z0-9_][a-zA-Z0-9_.-]*)?$`)
	kubeUser   = regexp.MustCompile(`^[0-9]{1,9}(:[0-9]{1,9})?$`)
	capability = regexp.MustCompile(`^[A-Z][A-Z_]{1,40}$`)
)

func (p Probe) tidy() Probe {
	p.Kind = cmp.Or(p.Kind, ProbeAuto)
	if p.Test == nil {
		p.Test = []string{}
	}
	return p
}

// Same compare deux vérifications, sans s'arrêter à la forme de leurs listes.
func (p Probe) Same(o Probe) bool { return reflect.DeepEqual(p.tidy(), o.tidy()) }

// Same compare deux jeux de réglages fins.
func (f Fine) Same(o Fine) bool {
	for _, x := range []*Fine{&f, &o} {
		x.Health, x.CapAdd, x.Relaunch = x.Health.tidy(), Caps(x.CapAdd), cmp.Or(x.Relaunch, RelaunchAlways)
	}
	return reflect.DeepEqual(f, o)
}

// Caps écrit les droits système sans leur préfixe, triés.
func Caps(list []string) []string {
	out := []string{}
	for _, c := range list {
		out = append(out, strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(c)), "CAP_"))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ProbeOf lit une vérification de Docker.
func ProbeOf(test []string, every, wait, start time.Duration, tries int) Probe {
	return probeOf(test, every, wait, start, tries).tidy()
}

func probeOf(test []string, every, wait, start time.Duration, tries int) Probe {
	p := Probe{Kind: ProbeCommand, Test: test, Restart: true, Tries: tries}
	for _, x := range []struct {
		d  time.Duration
		to *int
	}{{every, &p.Every}, {wait, &p.Wait}, {start, &p.Start}} {
		if x.d%time.Second != 0 {
			return Probe{Kind: ProbeKept}
		}
		*x.to = int(x.d / time.Second)
	}
	switch {
	case len(test) == 0 && p.Every+p.Wait+p.Start+tries == 0:
		return Probe{Kind: ProbeAuto}
	case len(test) == 1 && test[0] == "NONE":
		return Probe{Kind: ProbeNone}
	case len(test) < 2 || test[0] != "CMD" && test[0] != "CMD-SHELL" || HidesSecret(test[1:]):
		return Probe{Kind: ProbeKept}
	}
	return p
}

func (d Draft) checkFine() error {
	f, kube := d.Fine, d.Orchestrator == KindKubernetes
	h := f.Health
	switch {
	case f.Reserved.CPUs < 0 || f.Reserved.MemoryBytes < 0:
		return Refusal("Une réservation ne peut pas être négative.")
	case d.Limits.MemoryBytes > 0 && f.Reserved.MemoryBytes > d.Limits.MemoryBytes, d.Limits.CPUs > 0 && f.Reserved.CPUs > d.Limits.CPUs:
		return Refusal("Une réservation ne peut pas dépasser la limite du service.")
	case d.File != nil && strings.Contains(f.User, "$"): // une variable du fichier
	case f.User != "" && !account.MatchString(f.User):
		return Refusal("Le compte s'écrit comme « 1000 », « 1000:1000 » ou « www-data ».")
	case kube && f.User != "" && !kubeUser.MatchString(f.User):
		return Refusal("Kubernetes désigne un compte par son numéro, comme « 1000 » ou « 1000:1000 ».")
	case kube && cmp.Or(f.Relaunch, RelaunchAlways) != RelaunchAlways:
		return Refusal("Kubernetes relance toujours un programme qui s'arrête.")
	case kube && f.Init:
		return Refusal("Kubernetes n'a pas de programme de démarrage à ajouter au conteneur.")
	}
	for _, c := range Caps(f.CapAdd) {
		if !capability.MatchString(c) && (d.File == nil || !strings.Contains(c, "$")) {
			return Refusal("« " + c + " » n'est pas le nom d'un droit système. Il s'écrit comme « NET_BIND_SERVICE ».")
		}
	}
	switch h.Kind {
	case ProbeCommand:
		if len(h.Test) < 2 || h.Test[0] != "CMD" && h.Test[0] != "CMD-SHELL" || h.Test[0] == "CMD-SHELL" && len(h.Test) != 2 || strings.TrimSpace(strings.Join(h.Test[1:], "")) == "" {
			return Refusal("Écrivez la commande qui vérifie la santé du service.")
		}
	case ProbeHTTP, ProbeTCP:
		switch {
		case !kube:
			return Refusal("Docker ne vérifie un service que par une commande lancée dans son conteneur.")
		case h.Port == 0:
			return Refusal("Indiquez le port que la vérification doit joindre.")
		case h.Kind == ProbeHTTP && !strings.HasPrefix(h.Path, "/"):
			return Refusal("L'adresse à vérifier commence par « / ».")
		}
	}
	return nil
}
