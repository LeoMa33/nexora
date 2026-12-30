package core

import (
	"context"
	"time"
)

// Scan est ce qu'on sait des failles d'une image.
type Scan struct {
	Image string    `json:"image"`
	At    time.Time `json:"at"`
	// Known est faux si aucun logiciel n'a été reconnu dans l'image.
	Known    bool `json:"known"`
	Critical int  `json:"critical"`
	High     int  `json:"high"`
	Medium   int  `json:"medium"`
	Low      int  `json:"low"`
	// Fixable compte les failles critiques et élevées déjà corrigées ailleurs.
	Fixable int `json:"fixable"`
	// System est le système de l'image. Ended est vrai s'il n'est plus corrigé.
	System string `json:"system"`
	Ended  bool   `json:"ended"`
	// Flaws liste les plus graves.
	Flaws []Flaw `json:"flaws"`
}

type Flaw struct {
	ID        string `json:"id"`
	Severity  string `json:"severity" enum:"critical,high,medium,low"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed"`
	Title     string `json:"title"`
	Link      string `json:"link"`
}

type ScanOrder struct {
	Image string `json:"image"`
	// Pull télécharge l'image le temps de la recherche : Kubernetes garde les
	// siennes hors de portée de Docker.
	Pull bool          `json:"pull,omitempty"`
	Auth *RegistryAuth `json:"auth,omitempty"`
}

// ScanWait laisse le temps de télécharger la liste des failles.
const ScanWait = 4 * time.Minute

// Scanner cherche les failles connues d'une image présente sur le serveur.
type Scanner interface {
	Scan(ctx context.Context, o ScanOrder) (Scan, error)
	// EndScans rend la place prise par la liste des failles.
	EndScans(ctx context.Context) error
}
