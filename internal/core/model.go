// Package core contient les règles de Nexora. Il ne connaît ni Docker ni
// Kubernetes : les orchestrateurs lui parlent à travers des interfaces.
package core

import "time"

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
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	ShortName    string        `json:"shortName"`
	Stack        string        `json:"stack"`
	Orchestrator Kind          `json:"orchestrator" enum:"swarm,compose,kubernetes"`
	Image        string        `json:"image"`
	Digest       string        `json:"digest"`
	Mode         string        `json:"mode"`
	Desired      int           `json:"desired"`
	Running      int           `json:"running"`
	State        ServiceState  `json:"state" enum:"ok,degraded,down,stopped,updating,starting,done"`
	Issue        string        `json:"issue"`
	Ports        []Port        `json:"ports"`
	Networks     []string      `json:"networks"`
	Mounts       []Mount       `json:"mounts"`
	Env          []EnvVar      `json:"env"`
	Secrets      []FileRef     `json:"secrets"`
	Configs      []FileRef     `json:"configs"`
	Limits       Limits        `json:"limits"`
	Constraints  []string      `json:"constraints"`
	Tasks        []ServiceTask `json:"tasks"`
	CreatedAt    time.Time     `json:"createdAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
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
}

// EnvVar décrit une variable. Value reste vide quand Hidden vaut true : la
// valeur ne quitte jamais l'agent.
type EnvVar struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Hidden bool   `json:"hidden"`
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
}

// SecretOrder est une demande de changement envoyée à l'agent.
type SecretOrder struct {
	Value    []byte   `json:"value,omitempty"`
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
	// Entries liste les domaines, ou les ports (« :2222 »), que le reverse
	// proxy redirige vers la cible.
	Entries []string `json:"entries"`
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
}

// Compose décrit les projets Docker Compose d'un serveur.
type Compose struct {
	Services []Service `json:"services"`
	Networks []Network `json:"networks"`
	Links    []Link    `json:"links"`
	Missed   []Link    `json:"missed"`

	Directory []LinkSource `json:"directory"`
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
