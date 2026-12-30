package core

import (
	"context"
	"time"
)

// KubeAccess est ce qu'il faut pour parler à un cluster Kubernetes. Le serveur
// le garde chiffré et le confie à l'agent, qui ne l'écrit nulle part.
type KubeAccess struct {
	Address string `json:"address"` // hôte:port de l'API
	Name    string `json:"name"`    // nom attendu dans son certificat, vide si c'est l'hôte
	CA      []byte `json:"ca"`
	Token   string `json:"token,omitempty"`
	Cert    []byte `json:"cert,omitempty"`
	Key     []byte `json:"key,omitempty"`
	// Ours est vrai si Nexora a installé ce cluster.
	Ours bool `json:"ours,omitempty"`
}

// Kube est ce que l'agent sait du cluster Kubernetes relié. En cas de panne, il
// décrit le dernier état lu.
type Kube struct {
	// Gate est vrai si l'agent a un passage vers le réseau du serveur.
	Gate bool `json:"gate"`
	// Linked est vrai si l'agent a reçu un accès.
	Linked  bool       `json:"linked"`
	Ready   bool       `json:"ready"` // au moins une lecture a réussi
	Problem string     `json:"problem"`
	SeenAt  time.Time  `json:"seenAt"`
	Version string     `json:"version"`
	Nodes   []KubeNode `json:"nodes"`
	System  []KubePart `json:"system"`

	Services []Service `json:"services"`
	Networks []Network `json:"networks"`
	Volumes  []Volume  `json:"volumes"`
	Secrets  []Sealed  `json:"secrets"`
	Configs  []Sealed  `json:"configs"`
	Links    []Link    `json:"links"`
	Missed   []Link    `json:"missed"`

	// Near est vrai si le cluster tourne sur le serveur de l'agent : Docker et
	// Kubernetes peuvent alors se joindre.
	Near     bool       `json:"near"`
	Doors    []KubeDoor `json:"doors"`
	Passages []Passage  `json:"passages"`
	Moves    []Move     `json:"moves"`
	Sites    []KubeSpot `json:"sites"`

	// Routes sont les redirections des NPM du cluster, et Directory les noms
	// qu'ils peuvent joindre.
	Routes    []Route      `json:"routes"`
	Directory []LinkSource `json:"directory"`
}

// KubeSpot est un domaine auquel Kubernetes répond lui-même. Open est vrai si
// ce qui y répond a obtenu un port public.
type KubeSpot struct {
	Service string `json:"service"`
	Host    string `json:"host"`
	Open    bool   `json:"open"`
}

type KubeNode struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Control     bool   `json:"control"`
	Address     string `json:"address"`
	Version     string `json:"version"`
	CPUs        int    `json:"cpus"`
	MemoryBytes int64  `json:"memoryBytes"`
}

// KubePart est un composant du cluster lui-même, gardé hors de la carte.
type KubePart struct {
	Name  string       `json:"name"`
	State ServiceState `json:"state" enum:"ok,degraded,down,stopped,updating,starting,done"`
	Issue string       `json:"issue"`
}

// KubeSite dit si un serveur peut accueillir K3s, et ce qui s'y trouve déjà.
type KubeSite struct {
	// Installed est la version de K3s présente, vide s'il n'y en a pas.
	Installed string `json:"installed"`
	// Ours est vrai si Nexora a installé ce K3s.
	Ours   bool   `json:"ours"`
	Offer  string `json:"offer"` // version que Nexora installe
	Memory int64  `json:"memory"`
	Free   int64  `json:"free"`
	Disk   int64  `json:"disk"`
	CPUs   int    `json:"cpus"`
	// Blocks liste ce qui empêche l'installation, Warnings ce qui la fragilise.
	Blocks   []string `json:"blocks"`
	Warnings []string `json:"warnings"`
	// Pods et Virtual sont les plages d'adresses que K3s prendra.
	Pods    string `json:"pods"`
	Virtual string `json:"virtual"`
	// Public décrit les ports publics, une fois K3s installé par Nexora.
	Public KubePorts `json:"public"`
}

// KubePorts dit ce que Kubernetes peut ouvrir à Internet. Tout est fermé après
// l'installation : les ports 80 et 443 reviennent à votre reverse proxy.
type KubePorts struct {
	// Balancer laisse un service de type LoadBalancer prendre un port du serveur.
	Balancer bool `json:"balancer"`
	// Traefik répond aux domaines de Kubernetes sur 80 et 443. Il demande Balancer.
	Traefik bool `json:"traefik"`
}

type KubeAction string

const (
	KubeInstall KubeAction = "install"
	// KubeAdopt demande un accès à un K3s déjà là, sans rien y changer d'autre.
	KubeAdopt   KubeAction = "adopt"
	KubeUpgrade KubeAction = "upgrade"
	KubeRemove  KubeAction = "remove"
	KubeOpen    KubeAction = "ports"
)

// KubeWait est la durée laissée à une installation : le téléchargement fait
// environ 80 Mo, puis K3s tire ses propres images.
const KubeWait = 10 * time.Minute

// KubeKeeper relie l'agent à un cluster et installe K3s sur son serveur.
type KubeKeeper interface {
	LinkKube(ctx context.Context, a KubeAccess) error
	UnlinkKube(ctx context.Context) error
	KubeSite(ctx context.Context) (KubeSite, error)
	// TurnKube installe K3s, le met à jour ou le retire. L'accès n'est rendu
	// qu'après une installation.
	TurnKube(ctx context.Context, a KubeAction) (KubeAccess, error)
	SetKubePorts(ctx context.Context, p KubePorts) error
}
