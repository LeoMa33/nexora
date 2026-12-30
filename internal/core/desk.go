package core

import (
	"context"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// KubeRef désigne un objet de Kubernetes, quel que soit son type.
type KubeRef struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	Space    string `json:"space"`
	Name     string `json:"name"`
}

// KubeKind est un type d'objet que ce cluster connaît.
type KubeKind struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	Kind     string `json:"kind"`
	Spaced   bool   `json:"spaced"` // vit dans un espace de noms
}

type KubeThing struct {
	Space     string    `json:"space"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	// Owner est l'objet qui tient celui-ci : le modifier à la main ne dure pas.
	Owner string `json:"owner"`
}

// KubePaper est la définition d'un objet, sans ses valeurs sensibles.
type KubePaper struct {
	Text   string `json:"text"`
	Hidden int    `json:"hidden"` // valeurs masquées
	Owner  string `json:"owner"`
}

// KubeSheet est une définition à appliquer. Print vient de l'aperçu : si un
// objet a changé depuis, rien n'est appliqué.
type KubeSheet struct {
	Text  string `json:"text" minLength:"1" maxLength:"500000"`
	Print string `json:"print,omitempty"`
}

// KubeEdit est l'effet d'une définition sur un objet.
type KubeEdit struct {
	Kind   string `json:"kind"`
	Space  string `json:"space"`
	Name   string `json:"name"`
	Action string `json:"action" enum:"create,update,none"`
	Before string `json:"before"`
	After  string `json:"after"`
	// Notes dit ce que l'aperçu ne montre pas, Risks ce qui mérite une hésitation.
	Notes []string `json:"notes"`
	Risks []string `json:"risks"`
}

type KubeReview struct {
	Edits []KubeEdit `json:"edits"`
	Print string     `json:"print"`
}

// KubeDesk réunit ce qui n'existe que dans Kubernetes.
type KubeDesk struct {
	Spaces   []KubeSpace   `json:"spaces"`
	Scalers  []KubeScaler  `json:"scalers"`
	Charts   []KubeChart   `json:"charts"`
	Entries  []KubeEntry   `json:"entries"`
	Accounts []KubeAccount `json:"accounts"`
	// Helm est vrai si le cluster sait installer une application Helm, Metrics
	// s'il mesure la charge des pods.
	Helm    bool `json:"helm"`
	Metrics bool `json:"metrics"`
	// Fronts liste ce qui répond aux domaines : Traefik, le plus souvent.
	Fronts []string    `json:"fronts"`
	Certs  []KubeThing `json:"certs"`
}

type KubeSpace struct {
	Name   string      `json:"name"`
	System bool        `json:"system"`
	Pods   int         `json:"pods"`
	Quota  *KubeQuota  `json:"quota,omitempty"`
	Others []string    `json:"others"` // quotas posés par un autre outil
	Uses   []KubeUsage `json:"uses"`
}

// KubeUsage est ce qu'un quota compte. Zéro dans Limit veut dire sans limite.
type KubeUsage struct {
	What  string  `json:"what" enum:"cpu,memory,pods,storage"`
	Used  float64 `json:"used"`
	Limit float64 `json:"limit"`
}

// KubeQuota plafonne un espace de noms. Each est la part donnée à un conteneur
// qui n'annonce pas de limite : sans elle, Kubernetes refuserait de le lancer.
type KubeQuota struct {
	Space        string  `json:"space" pattern:"^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$"`
	CPUs         float64 `json:"cpus" minimum:"0" maximum:"4096"`
	MemoryBytes  int64   `json:"memoryBytes" minimum:"0"`
	Pods         int     `json:"pods" minimum:"0" maximum:"10000"`
	StorageBytes int64   `json:"storageBytes" minimum:"0"`
	EachCPUs     float64 `json:"eachCpus" minimum:"0" maximum:"4096"`
	EachMemory   int64   `json:"eachMemory" minimum:"0"`
}

func (q KubeQuota) Check() error {
	switch {
	case q.CPUs == 0 && q.MemoryBytes == 0 && q.Pods == 0 && q.StorageBytes == 0:
		return Refusal("Indiquez au moins un plafond.")
	case q.CPUs > 0 && (q.EachCPUs <= 0 || q.EachCPUs > q.CPUs):
		return Refusal("La part de processeur d'un conteneur sans limite doit être positive et tenir dans le plafond.")
	case q.MemoryBytes > 0 && (q.EachMemory <= 0 || q.EachMemory > q.MemoryBytes):
		return Refusal("La part de mémoire d'un conteneur sans limite doit être positive et tenir dans le plafond.")
	case q.MemoryBytes > 0 && q.EachMemory < 6<<20:
		return Refusal("Un conteneur a besoin d'au moins 6 Mo de mémoire.")
	case math.IsNaN(q.CPUs) || math.IsInf(q.CPUs, 0):
		return Refusal("Ce plafond est illisible.")
	}
	return nil
}

// KubeScaler fait varier le nombre de répliques avec la charge.
type KubeScaler struct {
	Service string `json:"service"` // vide si ce qu'il règle n'existe plus
	Space   string `json:"space"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	// CPU et Memory sont des pourcentages de la réservation, 0 si non suivis.
	CPU       int    `json:"cpu"`
	Memory    int    `json:"memory"`
	CPUNow    int    `json:"cpuNow"`
	MemoryNow int    `json:"memoryNow"`
	Running   int    `json:"running"`
	Wanted    int    `json:"wanted"`
	Problem   string `json:"problem"`
	// Custom est vrai s'il suit autre chose, que Nexora n'affiche pas.
	Custom bool `json:"custom"`
}

type ScalerOrder struct {
	Service string `json:"service" pattern:"^[a-z0-9]{10,64}$"`
	Min     int    `json:"min" minimum:"1" maximum:"500"`
	Max     int    `json:"max" minimum:"1" maximum:"500"`
	CPU     int    `json:"cpu" minimum:"0" maximum:"1000"`
	Memory  int    `json:"memory" minimum:"0" maximum:"1000"`
}

func (o ScalerOrder) Check() error {
	switch {
	case o.Min < 1:
		return Refusal("Il faut au moins une réplique.")
	case o.Max <= o.Min:
		return Refusal("Le maximum doit dépasser le minimum.")
	case o.CPU == 0 && o.Memory == 0:
		return Refusal("Choisissez au moins le processeur ou la mémoire à suivre.")
	}
	return nil
}

// KubeChart est une application Helm. Outside est vrai quand une autre
// commande l'a installée : Nexora la montre sans la modifier.
type KubeChart struct {
	Name    string `json:"name"`
	Space   string `json:"space"` // où l'application s'installe
	Chart   string `json:"chart"`
	Repo    string `json:"repo"`
	Version string `json:"version"` // demandée, vide pour la dernière
	State   string `json:"state" enum:"working,ready,failed"`
	Problem string `json:"problem"`
	Outside bool   `json:"outside"`
	// Release est le nombre de fois où elle a été installée ou mise à jour.
	Release   int       `json:"release"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type ChartOrder struct {
	Name    string `json:"name" pattern:"^[a-z0-9]([-a-z0-9]{0,51}[a-z0-9])?$"`
	Space   string `json:"space" pattern:"^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$"`
	Repo    string `json:"repo" maxLength:"500"`
	Chart   string `json:"chart" minLength:"1" maxLength:"500"`
	Version string `json:"version" maxLength:"100"`
	Values  string `json:"values" maxLength:"300000"`
	// Update est vrai pour une application déjà là.
	Update bool `json:"update"`
}

var chartName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (o ChartOrder) Check() error {
	if strings.HasPrefix(o.Chart, "oci://") {
		if o.Repo != "" {
			return Refusal("Une adresse oci:// se suffit : laissez le dépôt vide.")
		}
		return nil
	}
	if err := (ChartQuery{Repo: o.Repo}).Check(); err != nil {
		return err
	}
	if !chartName.MatchString(o.Chart) {
		return Refusal("Le nom de l'application est illisible.")
	}
	return nil
}

// ChartQuery interroge un dépôt Helm : ses applications, ou les réglages d'une
// version si Chart est rempli.
type ChartQuery struct {
	Repo    string `json:"repo"`
	Chart   string `json:"chart"`
	Version string `json:"version"`
}

func (q ChartQuery) Check() error {
	u, err := url.Parse(q.Repo)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return Refusal("L'adresse du dépôt ressemble à « https://charts.exemple.com ».")
	}
	return nil
}

type ChartShelf struct {
	Charts []ChartOffer `json:"charts"`
	Values string       `json:"values"`
	Error  string       `json:"error,omitempty"`
}

type ChartOffer struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Versions    []ChartVersion `json:"versions"`
}

type ChartVersion struct {
	Version string `json:"version"`
	App     string `json:"app"`
}

// ChartWait laisse le temps de lire un gros dépôt.
const ChartWait = 45 * time.Second

// KubeEntry répond à un domaine depuis Kubernetes (un « Ingress »).
type KubeEntry struct {
	Space string      `json:"space"`
	Name  string      `json:"name"`
	Host  string      `json:"host"`
	Paths []EntryPath `json:"paths"`
	Cert  string      `json:"cert"`
	Front string      `json:"front"`
	// Custom est vrai si elle a des réglages que Nexora n'affiche pas.
	Custom bool `json:"custom"`
}

type EntryPath struct {
	Path    string `json:"path" maxLength:"500" pattern:"^/"`
	Service string `json:"service" maxLength:"63" minLength:"1"` // adresse interne, dans le même espace
	Port    int    `json:"port" minimum:"1" maximum:"65535"`
}

type EntryOrder struct {
	Space string      `json:"space" pattern:"^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$"`
	Name  string      `json:"name" maxLength:"253"` // vide pour une nouvelle entrée
	Host  string      `json:"host" minLength:"1" maxLength:"253"`
	Paths []EntryPath `json:"paths" minItems:"1" maxItems:"50"`
	Cert  string      `json:"cert" maxLength:"253"`
	Front string      `json:"front" maxLength:"253"`
}

var entryHost = regexp.MustCompile(`^(\*\.)?([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])$`)

func (o EntryOrder) Check() error {
	if !entryHost.MatchString(o.Host) || net.ParseIP(o.Host) != nil {
		return Refusal("Ce domaine est illisible. Il ressemble à « site.exemple.com ».")
	}
	seen := []string{}
	for _, p := range o.Paths {
		if slices.Contains(seen, p.Path) {
			return Refusal("Le chemin " + p.Path + " figure deux fois.")
		}
		seen = append(seen, p.Path)
	}
	return nil
}

// KubeAccount est un accès limité au cluster, pour une personne ou un outil.
type KubeAccount struct {
	Name  string `json:"name"`
	Space string `json:"space"` // vide pour tout le cluster
	Right string `json:"right" enum:"view,edit,admin"`
	// Until est la fin du dernier accès donné.
	Until time.Time `json:"until"`
}

type AccountOrder struct {
	Name  string `json:"name" pattern:"^[a-z0-9]([-a-z0-9]{0,40}[a-z0-9])?$"`
	Space string `json:"space" pattern:"^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)?$"`
	Right string `json:"right" enum:"view,edit,admin"`
	Days  int    `json:"days" minimum:"1" maximum:"365"`
	// Renew donne un nouvel accès à un compte déjà là.
	Renew bool `json:"renew"`
}

// KubePass n'est montré qu'une fois.
type KubePass struct {
	Text  string    `json:"text"` // kubeconfig
	Until time.Time `json:"until"`
	// Tunnel est vrai si l'API du cluster n'est joignable que par une passerelle SSH.
	Tunnel bool `json:"tunnel"`
}

type DeskDo string

const (
	DeskSee         DeskDo = "see"
	DeskKinds       DeskDo = "kinds"
	DeskList        DeskDo = "list"
	DeskRead        DeskDo = "read"
	DeskReview      DeskDo = "review"
	DeskApply       DeskDo = "apply"
	DeskDrop        DeskDo = "drop"
	DeskScale       DeskDo = "scale"
	DeskUnscale     DeskDo = "unscale"
	DeskChart       DeskDo = "chart"
	DeskChartValues DeskDo = "chart-values"
	DeskChartDrop   DeskDo = "chart-drop"
	DeskEntry       DeskDo = "entry"
	DeskEntryDrop   DeskDo = "entry-drop"
	DeskSpace       DeskDo = "space"
	DeskQuota       DeskDo = "quota"
	DeskQuotaDrop   DeskDo = "quota-drop"
	DeskAccount     DeskDo = "account"
	DeskAccountDrop DeskDo = "account-drop"
)

// DeskAsk est une demande du bureau Kubernetes. Do choisit laquelle, un seul
// des autres champs la décrit. Une demande absente de cette liste est refusée.
type DeskAsk struct {
	Do      DeskDo       `json:"do"`
	Ref     KubeRef      `json:"ref"` // sert aussi à désigner ce qu'il faut retirer
	Sheet   KubeSheet    `json:"sheet"`
	Scaler  ScalerOrder  `json:"scaler"`
	Chart   ChartOrder   `json:"chart"`
	Entry   EntryOrder   `json:"entry"`
	Quota   KubeQuota    `json:"quota"`
	Account AccountOrder `json:"account"`
}

type DeskSaid struct {
	Desk   *KubeDesk   `json:"desk,omitempty"`
	Kinds  []KubeKind  `json:"kinds,omitempty"`
	Things []KubeThing `json:"things,omitempty"`
	Paper  *KubePaper  `json:"paper,omitempty"`
	Review *KubeReview `json:"review,omitempty"`
	Pass   *KubePass   `json:"pass,omitempty"`
}

// Clerk règle ce qui n'existe que dans Kubernetes.
type Clerk interface {
	AskDesk(ctx context.Context, a DeskAsk) (DeskSaid, error)
	AskCharts(ctx context.Context, q ChartQuery) (ChartShelf, error)
}
