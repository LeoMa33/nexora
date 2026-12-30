package core

// FileNote dit ce que Nexora peut changer dans le fichier Compose d'un service.
type FileNote struct {
	Path string `json:"path"`
	// FixedImage est vrai si la version vient d'une variable ou d'une image
	// construite sur le serveur.
	FixedImage bool `json:"fixedImage"`
	// Kept liste les réglages laissés tels quels, faute de pouvoir les afficher.
	Kept []string `json:"kept"`
}

// FilePreview montre ce qui changera dans un fichier, valeurs sensibles masquées.
type FilePreview struct {
	Path  string     `json:"path"`
	Lines []DiffLine `json:"lines"`
	Notes []string   `json:"notes"`
}

type DiffLine struct {
	Kind string `json:"kind" enum:"same,old,new,gap"`
	Text string `json:"text"`
}

// SourceFile est un fichier Compose lu sur un serveur.
type SourceFile struct {
	Path string `json:"path"`
	Text string `json:"text"`
}
