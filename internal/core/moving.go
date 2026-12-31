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
	Loose          []string // dossiers écrits hors de tout volume
	// Print change dès que le service est modifié.
	Print string
	// Restart est la règle de relance d'un service Compose, ôtée pendant qu'un
	// autre orchestrateur sert, puis remise.
	Restart string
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

// MoveOrder décrit un passage de Swarm ou Compose vers Kubernetes, ou de Compose
// vers Swarm. Links, Names, Domains, Public et Auths sont remplis par le serveur.
type MoveOrder struct {
	// To est l'orchestrateur d'arrivée : Kubernetes s'il est vide.
	To Kind `json:"to,omitempty"`
	// From est celui de départ, rempli par le serveur.
	From     Kind     `json:"from,omitempty"`
	Services []string `json:"services" minItems:"1" maxItems:"50"`
	Space    string   `json:"space" maxLength:"63"`
	// Try liste les services à lancer dès l'essai. Un robot lancé deux fois
	// répondrait en double.
	Try   []string `json:"try" maxItems:"50"`
	Print string   `json:"print,omitempty" maxLength:"64"`

	Links   []Link            `json:"links,omitempty"`
	Names   map[string]string `json:"names,omitempty"` // nom de chaque service cité dans Links
	Domains []MoveDomain      `json:"domains,omitempty"`
	Proxies []MoveProxy       `json:"proxies,omitempty"`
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

// MoveProxy est un NPM qui change lui-même de place. Dans Kubernetes, les noms
// qu'il appelle ne sont plus les mêmes : sa copie doit être corrigée.
type MoveProxy struct {
	Service string     `json:"service"`
	Token   string     `json:"token"`
	Turns   []MoveTurn `json:"turns"`
	Sites   []Site     `json:"sites"`
	// Back sert au retour : les cibles choisies depuis que Kubernetes sert.
	Back []Turn `json:"back"`
}

// MoveTurn est une cible de NPM, vers un service de Docker.
type MoveTurn struct {
	Service string `json:"service"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
}

// MovedTurn dit par quoi cette cible est remplacée dans la copie.
type MovedTurn struct {
	Proxy string `json:"proxy"` // NPM, tel que Swarm le connaît
	Name  string `json:"name"`
	Turn
}

// MovedSite compare la réponse d'un site par NPM et par sa copie. Un code vaut
// zéro sans réponse, et -1 tant qu'il n'a pas été demandé.
type MovedSite struct {
	Proxy string `json:"proxy"`
	Site
	Before int `json:"before"`
	After  int `json:"after"`
}

// Lost est vrai si un site qui répondait ne répond plus par la copie.
func (s MovedSite) Lost() bool { return s.After >= 0 && Down(s.After) && !Down(s.Before) }

// Down est vrai si NPM ne joint pas la cible d'un site.
func Down(code int) bool { return code == 0 || code >= 502 && code <= 504 }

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
	// Turns liste ce que la copie d'un NPM appellera autrement.
	Turns []MovedTurn `json:"turns"`
	Sites int         `json:"sites"` // sites contrôlés pendant l'essai
	// Closed liste les ports publics que Kubernetes n'a pas encore le droit d'ouvrir.
	Closed  []int    `json:"closed"`
	Refused []string `json:"refused"`
	// Networks et Joined ne servent qu'au passage vers Swarm : les réseaux à
	// créer, et ce qui y entre pour continuer de joindre les services déplacés.
	Networks []string `json:"networks"`
	Joined   []string `json:"joined"`
	// Loose dit quels services écrivent hors de tout volume : ces fichiers ne
	// suivent pas.
	Loose []string `json:"loose"`
	Print string   `json:"print"`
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

// Move est un passage en cours. Il est gardé dans l'orchestrateur d'arrivée : un
// arrêt de Nexora ne le fait pas oublier.
type Move struct {
	ID string `json:"id"`
	// Source et Target disent d'où viennent les services et où ils vont.
	Source   Kind          `json:"source" enum:"swarm,compose"`
	Target   Kind          `json:"target" enum:"swarm,kubernetes"`
	Space    string        `json:"space"`
	Fresh    bool          `json:"fresh"` // l'espace a été créé pour ce passage
	State    MoveState     `json:"state" enum:"copying,trial,switching,routing,live,returning,ending"`
	At       time.Time     `json:"at"`
	Services []MoveService `json:"services"`
	Volumes  []MoveVolume  `json:"volumes"`
	Passages []MovePassage `json:"passages"`
	Domains  []MovedDomain `json:"domains"`
	Turns    []MovedTurn   `json:"turns"`
	Sites    []MovedSite   `json:"sites"`
	// Networks sont les réseaux créés dans Swarm pour remplacer ceux de Compose.
	Networks []string `json:"networks"`
	// Problem est la raison du dernier échec.
	Problem string `json:"problem"`
	// Busy, Step et Percent décrivent le travail en cours.
	Busy    bool   `json:"busy"`
	Step    string `json:"step"`
	Percent int    `json:"percent"`
}

// Origin nomme l'orchestrateur de départ dans une phrase.
func (m Move) Origin() string {
	if m.Source == KindCompose {
		return "Compose"
	}
	return "Swarm"
}

// Trying est vrai tant que Swarm sert encore les visiteurs.
func (m Move) Trying() bool {
	return m.State == MoveCopying || m.State == MoveTrial || m.State == MoveSwitching
}

type MoveService struct {
	From     string `json:"from"` // identifiant de l'original
	Name     string `json:"name"`
	To       string `json:"to"` // identifiant de la copie
	As       string `json:"as"` // nom dans l'espace
	Replicas int    `json:"replicas"`
	Global   bool   `json:"global"`
	Try      bool   `json:"try"`
	// Published est retiré de Swarm pendant que Kubernetes sert, puis remis.
	Published []DraftPort `json:"published"`
	Print     string      `json:"print"`
	Restart   string      `json:"restart"`
	// Locals sont ses ports ouverts sur 127.0.0.1 seulement, que Swarm ne sait pas
	// publier : l'accès local de Nexora les reprend.
	Locals []MoveLocal `json:"locals"`
}

type MoveLocal struct {
	Port   int `json:"port"`
	Target int `json:"target"`
	// Relay est vrai si l'accès local de Nexora l'ouvrait déjà avant le passage.
	Relay bool `json:"relay"`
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
	Proxies []MoveProxy  `json:"proxies,omitempty"`
	// Spare liste les passages qui ne servent plus une fois l'original retiré.
	Spare []MovePassage `json:"spare,omitempty"`
}

// LooseText prévient de ce qui resterait dans l'ancien conteneur.
func LooseText(name string, folders []string) string {
	return name + " a écrit dans " + strings.Join(folders, ", ") + ", hors de tout volume. Ces fichiers restent dans l'ancien conteneur : ils ne suivent pas. S'ils comptent, donnez d'abord un volume à ce dossier."
}

// Mover fait passer des services d'un orchestrateur à un autre, sur demande
// seulement.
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
