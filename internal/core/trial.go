package core

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// TrialMode dit comment une nouvelle version remplace l'ancienne.
type TrialMode string

const (
	TrialCanary TrialMode = "canary" // une part des visiteurs, qui augmente
	TrialAside  TrialMode = "bg"     // personne, puis tout le monde
)

// TrialStep est l'étape d'un essai. L'orchestrateur la garde avec le service :
// Nexora peut redémarrer au milieu.
type TrialStep string

const (
	TrialStarting TrialStep = "start" // la nouvelle version démarre
	TrialRunning  TrialStep = "run"
	TrialEnding   TrialStep = "end" // l'ancien service prend la nouvelle version
)

// TrialSuffix termine le nom du service qui porte la nouvelle version.
const TrialSuffix = "-suivante"

// FirstShare est la part de visiteurs au début d'un essai canary.
const FirstShare = 5

// Trial décrit une nouvelle version lancée à côté de l'ancienne. Seul le service
// qui la porte est marqué.
type Trial struct {
	// Of est le service que cette version remplacera.
	Of   string    `json:"of"`
	Mode TrialMode `json:"mode" enum:"canary,bg"`
	Step TrialStep `json:"step" enum:"start,run,end"`
	// Share est la part des visiteurs qui la reçoit, de 0 à 100.
	Share int `json:"share"`
	// Auto renvoie tout le monde sur l'ancienne version si la nouvelle va mal.
	Auto bool `json:"auto"`
	// Halted dit pourquoi Nexora l'a fait.
	Halted string `json:"halted"`
	// Problem dit ce qui empêche l'essai d'avancer.
	Problem string `json:"problem"`
}

// TrialOrder lance une nouvelle version à côté d'un service.
type TrialOrder struct {
	Image string        `json:"image"`
	Mode  TrialMode     `json:"mode"`
	Auto  bool          `json:"auto"`
	Auth  *RegistryAuth `json:"auth,omitempty"`
}

// SplitOrder partage un domaine entre sa cible et une autre. Sans Host, il
// rend tout à la première.
type SplitOrder struct {
	ID    int    `json:"id"`
	Token string `json:"token"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Share int    `json:"share"`
}

// DomainAside est la seconde cible d'un domaine partagé.
type DomainAside struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Share   int    `json:"share"`
	Service string `json:"service"`
}

// Trier fait vivre une nouvelle version à côté de l'ancienne.
type Trier interface {
	StartTrial(ctx context.Context, id string, o TrialOrder) (Created, error)
	// NoteTrial garde l'avancement sur le service, sans le relancer.
	NoteTrial(ctx context.Context, id string, t Trial) error
}

// BadShare et BadAfter fixent quand une nouvelle version va mal : plus de 2 %
// d'erreurs sur 2 minutes, avec assez de requêtes pour juger.
const (
	BadShare = .02
	BadAfter = 2 * time.Minute
	BadCount = 20
)

var trialData = regexp.MustCompile(`postgres|postgis|timescale|pgvector|mariadb|mysql|percona|mongo|redis|valkey|elasticsearch|opensearch|influxdb|clickhouse|rabbitmq|etcd|minio`)

// TrialRefusal explique pourquoi un service ne peut pas avoir deux versions à
// la fois. Vide, il le peut.
func TrialRefusal(s Service) string {
	switch {
	case s.Orchestrator == KindCompose:
		return "Docker Compose ne sait pas lancer deux versions d'un même service."
	case s.Trial != nil:
		return "Ce service est lui-même une nouvelle version à l'essai."
	case trialData.MatchString(s.Image):
		return "Deux versions d'une base ne peuvent pas partager les mêmes données."
	case strings.Contains(s.Image, "nginx-proxy-manager"):
		return "C'est lui qui partage les visiteurs : il ne peut pas être partagé."
	case s.Mode != "replicated":
		return "Ce type de service n'existe qu'en un exemplaire par serveur ou par nom."
	case s.Desired == 0:
		return "Démarrez d'abord ce service."
	}
	for _, p := range s.Ports {
		if p.Mode == "host" {
			return "Il occupe un port du serveur, que deux versions ne peuvent pas partager."
		}
	}
	// Plusieurs répliques écrivent déjà ensemble : une version de plus ne change
	// rien. Seule, elle peut tenir son fichier pour elle, comme SQLite.
	if s.Desired == 1 {
		for _, m := range s.Mounts {
			if !m.ReadOnly && m.Type != "tmpfs" {
				return "Il écrit dans un volume, que deux versions ne peuvent pas partager sans risque."
			}
		}
	}
	return ""
}
