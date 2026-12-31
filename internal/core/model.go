// Package core contient les règles de Nexora. Il ne connaît ni Docker ni
// Kubernetes : les orchestrateurs lui parlent à travers des interfaces.
package core

import (
	"regexp"
	"time"
)

// Kind désigne un type d'orchestrateur.
type Kind string

const (
	KindSwarm      Kind = "swarm"
	KindCompose    Kind = "compose"
	KindKubernetes Kind = "kubernetes"
)

// Capability est une fonction qu'un orchestrateur déclare savoir faire.
// L'interface n'affiche que les fonctions déclarées.
type Capability string

const (
	CapLogs     Capability = "logs"
	CapMetrics  Capability = "metrics"
	CapStacks   Capability = "stacks"
	CapSecrets  Capability = "secrets"
	CapConfigs  Capability = "configs"
	CapNetworks Capability = "networks"
	CapVolumes  Capability = "volumes"
)

type Orchestrator struct {
	Kind         Kind         `json:"kind" enum:"swarm,compose,kubernetes"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Capabilities []Capability `json:"capabilities"`
	// Problem dit pourquoi il ne répond plus. Ses services montrent alors leur dernier état connu.
	Problem string `json:"problem"`
}

// ServiceState résume l'état d'un service pour l'affichage.
type ServiceState string

const (
	StateOK       ServiceState = "ok"
	StateDegraded ServiceState = "degraded"
	StateDown     ServiceState = "down"
	StateStopped  ServiceState = "stopped"
	StateUpdating ServiceState = "updating"
	StateStarting ServiceState = "starting"
	StateDone     ServiceState = "done"
)

type Service struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	ShortName    string       `json:"shortName"`
	Stack        string       `json:"stack"`
	Orchestrator Kind         `json:"orchestrator" enum:"swarm,compose,kubernetes"`
	Image        string       `json:"image"`
	Digest       string       `json:"digest"`
	Mode         string       `json:"mode"`
	Desired      int          `json:"desired"`
	Running      int          `json:"running"`
	State        ServiceState `json:"state" enum:"ok,degraded,down,stopped,updating,starting,done"`
	Issue        string       `json:"issue"`
	Ports        []Port       `json:"ports"`
	Networks     []string     `json:"networks"`
	Mounts       []Mount      `json:"mounts"`
	Env          []EnvVar     `json:"env"`
	Secrets      []FileRef    `json:"secrets"`
	Configs      []FileRef    `json:"configs"`
	Limits       Limits       `json:"limits"`
	// Hardened est vrai si ses programmes ne peuvent pas obtenir plus de droits.
	Hardened bool `json:"hardened"`
	// Privileged est vrai si son conteneur a tous les droits sur le serveur.
	Privileged  bool          `json:"privileged"`
	Constraints []string      `json:"constraints"`
	Tasks       []ServiceTask `json:"tasks"`
	// Previous est l'image de la version que Swarm peut remettre, si elle existe.
	Previous string `json:"previous"`
	// Releases liste les images que ce service a utilisées, la plus récente d'abord.
	Releases []Release `json:"releases"`
	// Relaunch dit ce que provoque une relance de ce service.
	Relaunch RelaunchPlan `json:"relaunch"`
	// Undone est vrai si Swarm a annulé ou suspendu la dernière mise à jour.
	Undone bool `json:"undone"`
	// Closed explique pourquoi Docker ne peut l'ajouter à aucun réseau, le cas échéant.
	Closed string `json:"closed"`
	// Exposes liste les ports annoncés par l'image, si elle est connue ici.
	Exposes []int `json:"exposes"`
	// Lost liste les réglages de Nexora que le service n'a plus.
	Lost []Lost `json:"lost"`
	// Task n'est rempli que pour un travail qui finit.
	Task *Task `json:"task,omitempty"`
	// Trial est rempli si ce service est la nouvelle version d'un autre, à l'essai.
	Trial *Trial `json:"trial,omitempty"`
	// Alone explique pourquoi deux versions ne peuvent pas tourner côte à côte.
	Alone string `json:"alone"`
	// Internet dit ce que le service peut joindre hors du serveur.
	Internet Internet `json:"internet"`
	// Calls liste les adresses d'Internet écrites dans ses variables.
	Calls []Outlet `json:"calls"`
	// Callers dit qui peut l'appeler. Kubernetes seul sait le limiter.
	Callers   *Callers  `json:"callers,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// RelaunchMode dit si un service reste joignable pendant qu'on le relance.
type RelaunchMode string

const (
	RelaunchSmooth RelaunchMode = "smooth" // la nouvelle copie prend le relais une fois prête
	RelaunchBrief  RelaunchMode = "brief"  // elle prend le relais dès son lancement, prête ou non
	RelaunchCut    RelaunchMode = "cut"    // l'ancienne s'arrête d'abord
)

// Release est une image utilisée par un service, avec l'empreinte qui permet de
// remettre exactement la même.
type Release struct {
	Image  string    `json:"image"`
	Digest string    `json:"digest"`
	At     time.Time `json:"at"`
}

type RelaunchPlan struct {
	Mode RelaunchMode `json:"mode" enum:"smooth,brief,cut"`
	// Reason explique une coupure.
	Reason string `json:"reason"`
	// Optional est vrai si l'utilisateur peut éviter la coupure en acceptant
	// que deux copies écrivent un instant dans le même volume.
	Optional bool `json:"optional"`
}

type Port struct {
	Target    int    `json:"target"`
	Published int    `json:"published"`
	Protocol  string `json:"protocol"`
	Mode      string `json:"mode"`
	// Address est vide quand le port est ouvert sur toutes les adresses.
	Address string `json:"address"`
	// Local est vrai si seul le serveur lui-même peut joindre ce port.
	Local bool `json:"local"`
}

type Mount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly"`
	// Size est la taille demandée pour un nouveau volume Kubernetes.
	Size int64 `json:"size,omitempty"`
}

// EnvVar décrit une variable. Value reste vide quand Hidden vaut true : la
// valeur ne quitte jamais l'agent.
type EnvVar struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Hidden bool   `json:"hidden"`
	// From dit d'où Kubernetes tire la valeur, comme « secret:nom/entrée ».
	From string `json:"from,omitempty"`
}

type FileRef struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Limits vaut zéro quand aucune limite n'est fixée.
type Limits struct {
	CPUs        float64 `json:"cpus"`
	MemoryBytes int64   `json:"memoryBytes"`
}

type ServiceTask struct {
	ID     string    `json:"id"`
	Slot   int       `json:"slot"`
	NodeID string    `json:"nodeId"`
	State  string    `json:"state"`
	Since  time.Time `json:"since"`
	Error  string    `json:"error"`
}

type Node struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Leader      bool   `json:"leader"`
	Ready       bool   `json:"ready"`
	Available   string `json:"availability"`
	Engine      string `json:"engine"`
	Platform    string `json:"platform"`
	CPUs        int    `json:"cpus"`
	MemoryBytes int64  `json:"memoryBytes"`
}

type Network struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Stack      string `json:"stack"`
	Driver     string `json:"driver"`
	Scope      string `json:"scope"`
	Internal   bool   `json:"internal"`
	Attachable bool   `json:"attachable"`
	Ingress    bool   `json:"ingress"`
	Encrypted  bool   `json:"encrypted"`
}

type Volume struct {
	Name   string `json:"name"`
	NodeID string `json:"nodeId"`
	Stack  string `json:"stack"`
	Driver string `json:"driver"`
	// Kube est vrai pour un volume du cluster Kubernetes.
	Kube bool `json:"kube"`
}

// VolumeOrder demande un volume vide, sans l'attacher à un service.
type VolumeOrder struct {
	Name string `json:"name" minLength:"1" maxLength:"128"`
	// NodeID est le serveur qui porte un volume de Docker.
	NodeID string `json:"nodeId,omitempty" maxLength:"64"`
	Kube   bool   `json:"kube"`
	// Stack est l'espace de noms, Size la taille demandée, pour Kubernetes.
	Stack string `json:"stack,omitempty" maxLength:"63"`
	Size  int64  `json:"size,omitempty" minimum:"0" maximum:"1125899906842624"`
}

var dockerVolume = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,127}$`)

// Check refuse un nom que l'orchestrateur n'accepterait pas.
func (o VolumeOrder) Check() error {
	switch {
	case o.Kube && !ValidKubeObject(o.Name):
		return Refusal("Dans Kubernetes, le nom d'un volume ne contient que des minuscules, des chiffres, des tirets et des points.")
	case o.Kube:
		return ValidSpace(o.Stack)
	case !dockerVolume.MatchString(o.Name):
		return Refusal("Le nom d'un volume ne contient que des lettres sans accent, des chiffres, des tirets et des points, et fait au moins 2 caractères.")
	}
	return nil
}

// Sealed est un secret ou un fichier de configuration. Son contenu n'est
// jamais demandé à l'orchestrateur.
type Sealed struct {
	// Outdated liste les services qui lisent encore une ancienne valeur.
	Outdated []string `json:"outdated"`
	// Reverts est vrai si redéployer la stack remettrait l'ancienne valeur.
	Reverts   bool      `json:"reverts"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Stack     string    `json:"stack"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Kube      bool      `json:"kube"`
	// Version compte les contenus d'un fichier de configuration.
	Version int `json:"version,omitempty"`
	// Keys liste les entrées d'un secret Kubernetes, sans leur valeur.
	Keys []string `json:"keys,omitempty"`
}

// SecretOrder est une demande de changement envoyée à l'agent.
type SecretOrder struct {
	Value    []byte   `json:"value,omitempty"`
	Key      string   `json:"key,omitempty"`
	Services []string `json:"services"`
}

// SecretChange dit quels services ont été relancés après un changement.
type SecretChange struct {
	Relaunched []string `json:"relaunched"`
	Failed     []string `json:"failed"`
}

// Link relie deux services. Il est déduit de la configuration.
type Link struct {
	From string `json:"from"`
	To   string `json:"to"`
	Port int    `json:"port"`
	Via  string `json:"via"`
	// Host est le nom que l'appelant utilise pour joindre la cible.
	Host string `json:"host"`
	// Entries liste les domaines, ou les ports (« :2222 »), que le reverse
	// proxy redirige vers la cible.
	Entries []string `json:"entries"`
	// Measured est vrai si la mesure du trafic a vu ce lien servir.
	Measured bool `json:"measured,omitempty"`
	// Why vaut « filtre » si une règle de Nexora refuse cet appel.
	Why string `json:"why,omitempty"`
}

// Member est un service à relier à un réseau, avec les noms qu'il doit y porter.
type Member struct {
	Service string   `json:"service" pattern:"^[a-z0-9]{10,64}$"`
	Names   []string `json:"names" maxItems:"10"`
}

// NetworkOrder modifie un réseau existant, ou en crée un si Create est rempli.
type NetworkOrder struct {
	Network    string   `json:"network"`
	Create     string   `json:"create"`
	Internal   bool     `json:"internal"`
	Local      bool     `json:"local"`      // réseau d'un seul serveur, pour Compose
	Attachable bool     `json:"attachable"` // ouvert aux conteneurs Compose
	Add        []Member `json:"add"`
	Remove     []string `json:"remove"`
	// Overlap liste les services à relancer sans coupure malgré un volume partagé.
	Overlap []string `json:"overlap"`
	Track   Track    `json:"-"`
}

// Track dit quel lien un changement de réseau concerne, pour le suivre sur la carte.
type Track struct {
	ID   string   `json:"id" pattern:"^[a-zA-Z0-9-]{8,64}$"`
	Kind WorkKind `json:"kind" enum:"link,repair,cut,network"`
	From string   `json:"from" maxLength:"64"`
	To   string   `json:"to" maxLength:"64"`
	// Name est le réseau concerné.
	Name string `json:"name" maxLength:"128"`
}

type WorkKind string

type WorkState string

const (
	WorkRunning WorkState = "running"
	WorkDone    WorkState = "done"
	WorkFailed  WorkState = "failed"
)

// LinkWork est un changement de réseau suivi jusqu'à son issue vérifiée.
type LinkWork struct {
	Track
	State    WorkState `json:"state" enum:"running,done,failed"`
	Services []string  `json:"services"`
	Since    time.Time `json:"since"`
	Problem  string    `json:"problem"`
}

// NetworkChange est ce qui a été vérifié après coup, pas ce qui a été demandé.
type NetworkChange struct {
	Network string         `json:"network"`
	Done    []string       `json:"done"`
	Failed  []ServiceFault `json:"failed"`
	// Pending liste les services que Swarm relance encore.
	Pending []string `json:"pending"`
}

type ServiceFault struct {
	Service string `json:"service"`
	Reason  string `json:"reason"`
}

// Attachment dit où en est un service qui rejoint ou quitte un réseau.
type Attachment struct {
	State  AttachmentState `json:"state"`
	Reason string          `json:"reason"`
}

type AttachmentState string

const (
	AttachmentDone    AttachmentState = "done"
	AttachmentPending AttachmentState = "pending"
	AttachmentFailed  AttachmentState = "failed"
)

type ServiceAction string

const (
	ActionRestart  ServiceAction = "restart"
	ActionScale    ServiceAction = "scale"
	ActionStop     ServiceAction = "stop"
	ActionStart    ServiceAction = "start"
	ActionRollback ServiceAction = "rollback"
	ActionRemove   ServiceAction = "remove"
)

type ServiceOrder struct {
	Action   ServiceAction `json:"action" enum:"restart,scale,stop,start,rollback,remove"`
	Replicas int           `json:"replicas" minimum:"0" maximum:"500"`
	Overlap  bool          `json:"overlap,omitempty"`
	// Purge efface aussi, à la suppression, les réglages que Nexora a gardés.
	Purge bool `json:"purge,omitempty"`
	// Volumes liste les volumes à supprimer avec le service.
	Volumes []string `json:"volumes,omitempty" maxItems:"100"`
}

// Route est une redirection lue dans la configuration d'un reverse proxy.
type Route struct {
	From     string   `json:"from"`
	Entries  []string `json:"entries"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	OnHost   bool     `json:"onHost"`   // Host désigne le serveur lui-même
	Loopback bool     `json:"loopback"` // y compris ses ports réservés
}

// Cluster est la vue complète d'un orchestrateur, lue depuis un manager.
type Cluster struct {
	Orchestrator Orchestrator `json:"orchestrator"`
	Nodes        []Node       `json:"nodes"`
	Services     []Service    `json:"services"`
	Networks     []Network    `json:"networks"`
	Secrets      []Sealed     `json:"secrets"`
	Configs      []Sealed     `json:"configs"`
	Links        []Link       `json:"links"`
	Missed       []Link       `json:"missed"`
	Directory    []LinkSource `json:"directory"`
	// Calls liste les adresses appelées sans passer par un nom.
	Calls  []Link   `json:"calls"`
	Absent []Absent `json:"absent"`
	Locals []Local  `json:"locals"`
}

// Compose décrit les projets Docker Compose d'un serveur.
type Compose struct {
	Services []Service `json:"services"`
	Networks []Network `json:"networks"`
	Links    []Link    `json:"links"`
	Missed   []Link    `json:"missed"`

	Directory []LinkSource `json:"directory"`
	Calls     []Link       `json:"calls"`
}

// NodeReport est ce qu'un serveur sait de lui-même.
type NodeReport struct {
	NodeID     string           `json:"nodeId"`
	Manager    bool             `json:"manager"`
	At         time.Time        `json:"at"`
	Host       HostUsage        `json:"host"`
	Services   map[string]Usage `json:"services"`
	Volumes    []Volume         `json:"volumes"`
	Containers []Container      `json:"containers"`
	Compose    Compose          `json:"compose"`
	Routes     []Route          `json:"routes"`
	Locals     []Local          `json:"locals"`
	Kube       *Kube            `json:"kube,omitempty"`
	// Cuts liste les services de Docker privés d'Internet sur ce serveur.
	Cuts []Cut `json:"cuts"`
	// Moves liste les passages de Compose vers Swarm.
	Moves []Move `json:"moves"`
}

// Container est un conteneur lancé à la main, sans Swarm ni Compose.
type Container struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	NodeID string `json:"nodeId"`
}

type HostUsage struct {
	CPU         float64 `json:"cpu"`
	MemoryUsed  int64   `json:"memoryUsed"`
	MemoryTotal int64   `json:"memoryTotal"`
	DiskUsed    int64   `json:"diskUsed"`
	DiskTotal   int64   `json:"diskTotal"`
}

// Usage est la consommation d'un service. CPU est un pourcentage de la
// machine entière, RxRate et TxRate sont en octets par seconde.
type Usage struct {
	CPU    float64 `json:"cpu"`
	Memory int64   `json:"memory"`
	RxRate float64 `json:"rxRate"`
	TxRate float64 `json:"txRate"`
}

// Add cumule la consommation de plusieurs répliques.
func (u Usage) Add(o Usage) Usage {
	return Usage{u.CPU + o.CPU, u.Memory + o.Memory, u.RxRate + o.RxRate, u.TxRate + o.TxRate}
}

type LogLine struct {
	At     time.Time `json:"at"`
	Stream string    `json:"stream"`
	TaskID string    `json:"taskId"`
	Text   string    `json:"text"`
}
