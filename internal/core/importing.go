package core

import (
	"context"
	"time"
)

// ImportOrder est un fichier Compose à déployer dans une stack Swarm, ou dans un
// espace de noms de Kubernetes.
type ImportOrder struct {
	Orchestrator Kind `json:"orchestrator"`
	// Near dit que Docker et Kubernetes se joignent. Rempli par le serveur.
	Near  bool   `json:"near,omitempty"`
	Stack string `json:"stack" maxLength:"63"`
	Text  string `json:"text" minLength:"1" maxLength:"1000000"`
	// Env est le contenu du fichier .env, pour les variables « ${NOM} ».
	Env string `json:"env" maxLength:"200000"`
	// Folder est le dossier du projet sur le serveur, base des chemins « ./ ».
	Folder string `json:"folder" maxLength:"400"`
	// Values donne ce qui manque au fichier, par clé de Need.
	Values map[string]string `json:"values"`
	// Print est l'empreinte de l'aperçu confirmé. Vide pour un simple aperçu.
	Print string `json:"print,omitempty" maxLength:"64"`
	// Auths ouvre les registres privés, par image. Rempli par le serveur.
	Auths map[string]*RegistryAuth `json:"auths,omitempty"`
}

// Need est une information absente du fichier.
type Need struct {
	Key  string `json:"key"`
	Kind string `json:"kind" enum:"variable,secret,config,envfile,folder"`
	Name string `json:"name"`
}

type ImportService struct {
	// ID est vide si le service sera créé.
	ID    string `json:"id"`
	Name  string `json:"name"`
	Draft Draft  `json:"draft"`
	// Before décrit le service en place. Les réseaux y sont nommés, comme dans Draft.
	Before *Draft `json:"before,omitempty"`
	// Kept liste les changements de Nexora remis par-dessus le fichier.
	Kept []Lost `json:"kept"`
	// Changed est faux si le service est déjà comme le fichier le demande.
	Changed bool `json:"changed"`
	// Restarts dit que Swarm remplacera les copies en marche.
	Restarts bool         `json:"restarts"`
	Notes    []string     `json:"notes"`
	Relaunch RelaunchPlan `json:"relaunch"`
}

// ImportPlan est l'aperçu d'un import. Rien n'est encore modifié.
type ImportPlan struct {
	Stack    string          `json:"stack"`
	Services []ImportService `json:"services"`
	Networks []string        `json:"networks"` // à créer
	Secrets  []string        `json:"secrets"`  // à créer
	Configs  []string        `json:"configs"`  // à créer
	// Left liste les services de la stack absents du fichier, laissés en place.
	Left  []string `json:"left"`
	Needs []Need   `json:"needs"`
	// Refused dit ce qui empêche l'import.
	Refused []string `json:"refused"`
	Print   string   `json:"print"`
}

// ImportResult dit ce qui a été fait, service par service.
type ImportResult struct {
	Done   []string `json:"done"`
	Failed []string `json:"failed"`
}

// ImportWait laisse le temps de lire les registres et d'ouvrir des passages.
const ImportWait = 3 * time.Minute

// Importer déploie un fichier Compose.
type Importer interface {
	PlanImport(ctx context.Context, order ImportOrder) (ImportPlan, error)
	Import(ctx context.Context, order ImportOrder) (ImportResult, error)
}
