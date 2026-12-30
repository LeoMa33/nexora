package core

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Blueprint est tout ce qu'un service demande, dit sans les mots de son
// orchestrateur. Il porte les vraies valeurs : il ne sort jamais de l'agent.
type Blueprint struct {
	ID, Name, Short, Stack string
	Image                  string // avec son empreinte
	Replicas               int
	Global                 bool
	Entrypoint, Args, Env  []string
	User                   string // numéros, « 1000:1000 »
	Groups                 []int64
	Dir, Hostname          string
	Hosts                  []string // « adresse nom »
	TTY, Stdin, ReadOnly   bool
	NoNewPrivileges        bool
	StartFirst             bool
	Grace                  time.Duration
	CapAdd, CapDrop        []string
	Health                 *Health
	Limits, Reserved       Limits
	Mounts                 []BlueMount
	Secrets, Configs       []BlueFile
	Published              []DraftPort
	Exposes                []int // annoncés par l'image, peut-être inutilisés
	// Notes dit ce que Kubernetes fera autrement, Refused ce qu'il ne sait pas faire.
	Notes, Refused []string
	// Print change dès que le service est modifié.
	Print string
}

type Health struct {
	Test                           []string // sous la forme de Docker
	Interval, Timeout, StartPeriod time.Duration
	Retries                        int
}

type BlueMount struct {
	Mount
	Subpath string
	Shared  bool // le dossier du serveur sert tel quel, il n'est pas copié
}

// BlueFile est un secret ou un fichier de configuration.
type BlueFile struct {
	ID, Name, Path string
	UID            string
	Mode           uint32
	Data           []byte // vide pour un secret tant qu'il n'a pas été demandé
}

// MoveOrder décrit un passage de Swarm vers Kubernetes. Links, Names, Domains,
// Public et Auths sont remplis par le serveur.
type MoveOrder struct {
	Services []string `json:"services" minItems:"1" maxItems:"50"`
	Space    string   `json:"space" maxLength:"63"`
	// Try liste les services à lancer dès l'essai. Un robot lancé deux fois
	// répondrait en double.
	Try   []string `json:"try" maxItems:"50"`
	Print string   `json:"print,omitempty" maxLength:"64"`

	Links   []Link            `json:"links,omitempty"`
	Names   map[string]string `json:"names,omitempty"` // nom de chaque service cité dans Links
	Domains []MoveDomain      `json:"domains,omitempty"`
	// Public est vrai si Kubernetes a le droit d'ouvrir des ports publics.
	Public bool                     `json:"public,omitempty"`
	Auths  map[string]*RegistryAuth `json:"auths,omitempty"`
}

// MoveDomain est un domaine de NPM qui mène à un service déplacé. Order le
// décrit en entier : NPM le remplace d'un bloc.
type MoveDomain struct {
	NPM     string      `json:"npm"`
	Service string      `json:"service"`
	Order   DomainOrder `json:"order"`
}

// MovePlan est l'aperçu d'un passage. Rien n'est encore modifié.
type MovePlan struct {
	Space    string       `json:"space"`
	Services []MoveItem   `json:"services"`
	Volumes  []MoveVolume `json:"volumes"`
	Secrets  []string     `json:"secrets"`
	Configs  []string     `json:"configs"`
	Passages []MoveCall   `json:"passages"`
	// Left liste les services restés sur Swarm qui appellent un service déplacé.
	Left    []MoveCall `json:"left"`
	Domains []string   `json:"domains"`
	// Closed liste les ports publics que Kubernetes n'a pas encore le droit d'ouvrir.
	Closed  []int    `json:"closed"`
	Refused []string `json:"refused"`
	Print   string   `json:"print"`
}

type MoveItem struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	To       string      `json:"to"` // nom dans Kubernetes, sans l'espace
	Image    string      `json:"image"`
	Replicas int         `json:"replicas"`
	Ports    []DraftPort `json:"ports"` // publics
	// Doubles est vrai si une seconde copie risque d'agir deux fois au dehors.
	Doubles bool     `json:"doubles"`
	Notes   []string `json:"notes"`
}

type MoveVolume struct {
	From   string `json:"from"` // volume Docker, ou dossier du serveur
	Folder bool   `json:"folder"`
	To     string `json:"to"`
	Bytes  int64  `json:"bytes"`
}

// MoveCall est un appel entre un service déplacé et un service qui reste.
type MoveCall struct {
	From string `json:"from"`
	To   string `json:"to"`
	Host string `json:"host"` // nom employé aujourd'hui
	Port int    `json:"port"`
}

type MoveState string

const (
	MoveCopying   MoveState = "copying"
	MoveTrial     MoveState = "trial"     // la copie tourne à côté, sans visiteur
	MoveSwitching MoveState = "switching" // Swarm arrêté, Kubernetes pas encore prêt
	MoveRouting   MoveState = "routing"   // Kubernetes prêt, NPM change de cible
	MoveLive      MoveState = "live"      // Kubernetes sert, Swarm garde de quoi revenir
	MoveReturning MoveState = "returning"
	MoveEnding    MoveState = "ending"
)

// Move est un passage en cours. Il est gardé dans le cluster lui-même : un
// arrêt de Nexora ne le fait pas oublier.
type Move struct {
	ID       string        `json:"id"`
	Space    string        `json:"space"`
	Fresh    bool          `json:"fresh"` // l'espace a été créé pour ce passage
	State    MoveState     `json:"state" enum:"copying,trial,switching,routing,live,returning,ending"`
	At       time.Time     `json:"at"`
	Services []MoveService `json:"services"`
	Volumes  []MoveVolume  `json:"volumes"`
	Passages []MovePassage `json:"passages"`
	Domains  []MovedDomain `json:"domains"`
	// Problem est la raison du dernier échec.
	Problem string `json:"problem"`
	// Busy, Step et Percent décrivent le travail en cours.
	Busy    bool   `json:"busy"`
	Step    string `json:"step"`
	Percent int    `json:"percent"`
}

type MoveService struct {
	From     string `json:"from"` // identifiant dans Swarm
	Name     string `json:"name"`
	To       string `json:"to"` // identifiant dans Kubernetes
	As       string `json:"as"` // nom dans l'espace
	Replicas int    `json:"replicas"`
	Global   bool   `json:"global"`
	Try      bool   `json:"try"`
	// Published est retiré de Swarm pendant que Kubernetes sert, puis remis.
	Published []DraftPort `json:"published"`
	Print     string      `json:"print"`
}

type MovePassage struct {
	ID   string `json:"id"`
	Port int    `json:"port"`
}

// MovedDomain retient où menait un domaine avant la bascule.
type MovedDomain struct {
	NPM  string `json:"npm"`
	ID   int    `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

type MoveAction string

const (
	MoveSwitch MoveAction = "switch" // Kubernetes prend le relais
	MoveReturn MoveAction = "return" // Swarm reprend
	MoveDrop   MoveAction = "drop"   // retirer la copie
	MoveFinish MoveAction = "finish" // retirer l'original
)

// MoveStep fait avancer un passage. Domains est rempli par le serveur.
type MoveStep struct {
	ID     string     `json:"id"`
	Action MoveAction `json:"action"`
	// Data ramène dans Swarm les données écrites depuis la bascule.
	Data    bool         `json:"data"`
	Volumes []string     `json:"volumes"` // volumes Docker à supprimer avec l'original
	Domains []MoveDomain `json:"domains,omitempty"`
}

// Mover fait passer des services de Swarm à Kubernetes, sur demande seulement.
type Mover interface {
	PlanMove(ctx context.Context, o MoveOrder) (MovePlan, error)
	// StartMove lance la copie et rend la main. Move en dit l'avancement.
	StartMove(ctx context.Context, o MoveOrder) error
	StepMove(ctx context.Context, o MoveStep) error
}

// MovePlanWait laisse le temps de mesurer de gros volumes.
const MovePlanWait = 2 * time.Minute

var outOfName = regexp.MustCompile(`[^a-z0-9]+`)

// KubeSlug donne un nom que Kubernetes accepte, le plus proche possible.
func KubeSlug(name string) string {
	name = strings.Trim(outOfName.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		name = "s-" + name
	}
	return strings.TrimRight(name[:min(len(name), 63)], "-")
}

// ValidKubeName vaut pour un service, un espace ou une adresse.
func ValidKubeName(name string) bool { return kubeName.MatchString(name) }

// Readdress remplace un nom d'hôte dans la valeur d'une variable. Un nom de base
// ou d'utilisateur identique n'est pas touché.
func Readdress(value, from, to string) string {
	if value == from {
		return to
	}
	out := ""
	for rest := value; ; {
		i := strings.Index(rest, from)
		if i < 0 {
			return out + rest
		}
		before, after := out+rest[:i], rest[i+len(from):]
		out = before
		starts := before == "" || strings.HasSuffix(before, "//") || strings.HasSuffix(before, "@") || strings.HasSuffix(before, ",")
		ends := after == "" || strings.ContainsAny(after[:1], ":/,?;")
		// « //nom:motdepasse@hôte » : ce qui précède « @ » est un compte.
		account, _, _ := strings.Cut(after, "/")
		if starts && ends && (strings.HasSuffix(before, "@") || !strings.Contains(account, "@")) {
			out += to
		} else {
			out += from
		}
		rest = after
	}
}

// AddOnce ajoute une phrase si elle n'y est pas déjà.
func AddOnce(list []string, text string) []string {
	if slices.Contains(list, text) {
		return list
	}
	return append(list, text)
}
