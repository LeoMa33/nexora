package core

import "context"

// Definition est la description d'un service au format Compose, écrite à la
// main. Les valeurs sensibles y sont masquées.
type Definition struct {
	Text    string `json:"text"`
	Version uint64 `json:"version"`
	Masked  bool   `json:"masked"`
}

// DefinitionOrder propose un nouveau texte. Sans Apply, rien ne change.
type DefinitionOrder struct {
	Text    string        `json:"text" minLength:"1" maxLength:"200000"`
	Version uint64        `json:"version"`
	Apply   bool          `json:"apply"`
	Auth    *RegistryAuth `json:"auth,omitempty"`
}

// DefinitionPlan est ce que le nouveau texte changerait.
type DefinitionPlan struct {
	Image string `json:"image"`
	// Notes liste ce que Swarm ne reprend pas du texte.
	Notes   []string `json:"notes"`
	Changed bool     `json:"changed"`
	// Restarts est faux si seules les répliques changent, par exemple.
	Restarts bool         `json:"restarts"`
	Relaunch RelaunchPlan `json:"relaunch"`
}

// Writer lit et modifie la définition d'un service.
type Writer interface {
	Definition(ctx context.Context, id string) (Definition, error)
	Redefine(ctx context.Context, id string, order DefinitionOrder) (DefinitionPlan, error)
}
