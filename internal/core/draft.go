package core

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// Draft décrit un service tel qu'on le crée ou le modifie dans Nexora. Il ne
// porte que les réglages proposés à l'écran : l'orchestrateur garde les autres.
type Draft struct {
	// Orchestrator est vide pour Swarm.
	Orchestrator Kind   `json:"orchestrator,omitempty" enum:"swarm,compose,kubernetes"`
	Name         string `json:"name" maxLength:"63"`
	Stack        string `json:"stack" maxLength:"63"`
	Mode         string `json:"mode" enum:"replicated,global,replicated-job,global-job,stateful"`
	Replicas     int    `json:"replicas" minimum:"0" maximum:"500"`
	Image        string `json:"image" minLength:"1" maxLength:"400"`
	// Refresh reprend la dernière image publiée sous la même version.
	Refresh bool `json:"refresh"`
	// Command reste vide et CommandHidden vaut vrai si la commande contient un secret.
	Command       []string    `json:"command" maxItems:"200"`
	CommandHidden bool        `json:"commandHidden"`
	Env           []EnvVar    `json:"env" maxItems:"500"` // Hidden garde la valeur en place
	Ports         []DraftPort `json:"ports" maxItems:"100"`
	Mounts        []Mount     `json:"mounts" maxItems:"100"`
	Networks      []string    `json:"networks" maxItems:"50"`
	NewNetwork    string      `json:"newNetwork" maxLength:"63"`
	Secrets       []DraftFile `json:"secrets" maxItems:"100"`
	Configs       []DraftFile `json:"configs" maxItems:"100"`
	Limits        Limits      `json:"limits"`
	Fine          Fine        `json:"fine"`
	// StartFirst lance la nouvelle version avant d'arrêter l'ancienne.
	StartFirst   bool `json:"startFirst"`
	AutoRollback bool `json:"autoRollback"`
	// Version est celle du service lu : une modification faite ailleurs
	// entre-temps ne doit pas être écrasée.
	Version uint64 `json:"version"`
	// File n'est là que pour un service décrit dans un fichier Compose.
	File *FileNote `json:"file,omitempty"`
}

type DraftPort struct {
	Target    int    `json:"target" minimum:"1" maximum:"65535"`
	Published int    `json:"published" minimum:"0" maximum:"65535"`
	Protocol  string `json:"protocol" enum:"tcp,udp,sctp"`
	// Mode dit qui atteint ce port. Les trois derniers sont ceux de Kubernetes :
	// le cluster seul, un port élevé du serveur, ou le port lui-même.
	Mode string `json:"mode" enum:"ingress,host,cluster,node,balancer"`
}

// DraftFile relie un secret ou un fichier. Value en crée un nouveau.
type DraftFile struct {
	Name  string `json:"name" minLength:"1" maxLength:"64"`
	Path  string `json:"path" minLength:"1" maxLength:"400"`
	Value string `json:"value,omitempty" maxLength:"512000"`
	// Key est une entrée d'un secret Kubernetes. Vide, Path est un dossier qui
	// les contient toutes.
	Key string `json:"key,omitempty" maxLength:"253"`
}

// RegistryAuth ouvre un registre privé.
type RegistryAuth struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type DraftOrder struct {
	Draft Draft         `json:"draft"`
	Auth  *RegistryAuth `json:"auth,omitempty"`
}

type ImageQuery struct {
	Image string        `json:"image"`
	Auth  *RegistryAuth `json:"auth,omitempty"`
}

// ImageFacts est ce qu'une image annonce d'elle-même.
type ImageFacts struct {
	Ports  []int   `json:"ports"`
	Health *Health `json:"health,omitempty"`
	// Revision est l'envoi Git dont l'image dit venir.
	Revision string `json:"revision,omitempty"`
	Refused  string `json:"refused,omitempty"`
}

// Versions liste les versions publiées d'une image, de la plus récente à la
// plus ancienne.
type Versions struct {
	Versions []string `json:"versions"`
	// Partial est vrai si le registre en a d'autres.
	Partial bool `json:"partial"`
}

// SealedOrder crée un secret.
type SealedOrder struct {
	Key   string `json:"key,omitempty"`
	Kube  bool   `json:"kube,omitempty"`
	Name  string `json:"name"`
	Stack string `json:"stack"`
	Value []byte `json:"value"`
}

type Created struct {
	ID string `json:"id"`
}

var (
	serviceName = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9])?$`)
	sealedName  = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]{0,62}[a-zA-Z0-9])?$`)
	kubeObject  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	kubeKey     = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	kubeEnv     = regexp.MustCompile(`^[^=\s\x00-\x1f]+$`)
	volumeName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,254}$`)
)

func ValidSealedName(name string) bool { return sealedName.MatchString(name) }

// Reserved est vrai pour ce qui fait marcher Nexora.
func Reserved(name string) bool { return name == "nexora" || strings.HasPrefix(name, "nexora_") }

// FullName est le nom du service dans l'orchestrateur, stack comprise.
func (d Draft) FullName() string {
	if d.Orchestrator == KindKubernetes {
		return cmp.Or(d.Stack, "default") + "/" + d.Name
	}
	if d.Stack == "" {
		return d.Name
	}
	return d.Stack + "_" + d.Name
}

// Check refuse ce que l'orchestrateur accepterait mais qui ne marcherait pas,
// et ce qui toucherait à Nexora.
func (d Draft) Check() error {
	kube := d.Orchestrator == KindKubernetes
	if kube {
		if err := d.checkKube(); err != nil {
			return err
		}
	}
	switch {
	case !kube && !serviceName.MatchString(d.FullName()):
		return Refusal("Le nom du service contient des lettres sans accent, des chiffres et des tirets, 63 au plus avec celui de la stack.")
	case Reserved(d.Stack), Reserved(d.FullName()):
		return Refusal("Ce nom est réservé à Nexora.")
	case strings.TrimSpace(d.Image) != d.Image || strings.ContainsAny(d.Image, " \t\n"):
		return Refusal("Le nom de l'image contient un espace.")
	}
	seen := map[string]bool{}
	for _, e := range d.Env {
		if e.Name == "" || strings.ContainsAny(e.Name, "=\x00\n") || strings.Contains(e.Value, "\x00") {
			return Refusal("Le nom d'une variable est vide ou contient un signe « = ».")
		}
		if seen[e.Name] {
			return Refusal("La variable " + e.Name + " est écrite deux fois.")
		}
		seen[e.Name] = true
	}
	clear(seen)
	for _, m := range d.Mounts {
		switch {
		case !strings.HasPrefix(m.Target, "/"):
			return Refusal("Le chemin d'un volume dans le conteneur commence par « / ».")
		case seen[m.Target]:
			return Refusal("Deux volumes utilisent le même chemin : " + m.Target + ".")
		case m.Type == "bind" && !strings.HasPrefix(m.Source, "/"):
			return Refusal("Le dossier du serveur doit être un chemin complet, qui commence par « / ».")
		case m.Type == "volume" && m.Source != "" && !volumeName.MatchString(m.Source):
			return Refusal("Le nom d'un volume contient des lettres sans accent, des chiffres, des tirets et des points.")
		case m.Type == "volume" && Reserved(m.Source):
			return Refusal("Ce volume contient les données de Nexora.")
		}
		seen[m.Target] = true
	}
	for _, list := range [][]DraftFile{d.Secrets, d.Configs} {
		clear(seen)
		for _, f := range list {
			if Reserved(f.Name) {
				return Refusal("Les secrets et fichiers de Nexora ne se partagent pas.")
			}
			if f.Value != "" && !sealedName.MatchString(f.Name) {
				return Refusal("Le nom d'un secret ou d'un fichier contient des lettres sans accent, des chiffres, des tirets et des points.")
			}
			if f.Path == "" || seen[f.Path] || kube && !strings.HasPrefix(f.Path, "/") {
				return Refusal("Chaque secret ou fichier a besoin de son propre chemin.")
			}
			seen[f.Path] = true
		}
	}
	return d.checkFine()
}

// ValidSpace refuse les espaces de noms que Kubernetes garde pour lui.
func ValidSpace(name string) error {
	switch {
	case name != "" && !kubeName.MatchString(name):
		return Refusal("Dans Kubernetes, un nom ne contient que des minuscules, des chiffres et des tirets, et commence par une lettre.")
	case strings.HasPrefix(name, "kube-"):
		return Refusal("Les noms qui commencent par « kube- » appartiennent à Kubernetes.")
	}
	return nil
}

func (d Draft) checkKube() error {
	if err := ValidSpace(d.Stack); err != nil {
		return err
	}
	if !kubeName.MatchString(d.Name) {
		return Refusal("Dans Kubernetes, un nom ne contient que des minuscules, des chiffres et des tirets, et commence par une lettre.")
	}
	for _, e := range d.Env {
		if !kubeEnv.MatchString(e.Name) {
			return Refusal("Kubernetes n'accepte pas le nom de variable « " + e.Name + " ».")
		}
		if e.From != "" && !e.Hidden {
			if kind, rest, _ := strings.Cut(e.From, ":"); kind != "secret" || strings.Count(rest, "/") != 1 {
				return Refusal("Choisissez le secret et l'entrée que lit la variable " + e.Name + ".")
			}
		}
	}
	for _, p := range d.Ports {
		switch {
		case p.Mode != d.Ports[0].Mode:
			return Refusal("Kubernetes ouvre tous les ports d'un service de la même façon.")
		case p.Mode == "ingress" || p.Mode == "host":
			return Refusal("Cette ouverture de port n'existe pas dans Kubernetes.")
		case p.Mode == "node" && p.Published != 0 && (p.Published < 30000 || p.Published > 32767):
			return Refusal("Kubernetes n'ouvre sur le serveur que les ports 30000 à 32767.")
		}
	}
	for _, m := range d.Mounts {
		if m.Type == "volume" && !kubeObject.MatchString(m.Source) {
			return Refusal("Dans Kubernetes, le nom d'un volume ne contient que des minuscules, des chiffres, des tirets et des points.")
		}
	}
	for _, f := range slices.Concat(d.Secrets, d.Configs) {
		if !kubeObject.MatchString(f.Name) {
			return Refusal("Dans Kubernetes, le nom d'un secret ou d'un fichier ne contient que des minuscules, des chiffres, des tirets et des points.")
		}
		if f.Key != "" && !kubeKey.MatchString(f.Key) {
			return Refusal("Le nom d'une entrée ne contient que des lettres, des chiffres, des tirets et des points.")
		}
	}
	return nil
}

// ValidKubeObject vaut pour un volume, un secret ou un fichier de Kubernetes.
func ValidKubeObject(name string) bool { return len(name) <= 253 && kubeObject.MatchString(name) }

// HidesSecret est vrai si une commande semble contenir un mot de passe.
func HidesSecret(command []string) bool {
	if sensitiveName.MatchString(strings.Join(command, " ")) {
		return true
	}
	for _, c := range command {
		if IsSensitive("", c) {
			return true
		}
	}
	return false
}
