package core

import (
	"context"
	"time"
)

// EnginePackage est un paquet de Docker à mettre à jour.
type EnginePackage struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
}

type EngineRunState string

const (
	EngineRunning  EngineRunState = "running"
	EngineDone     EngineRunState = "done"
	EngineReverted EngineRunState = "reverted" // l'ancienne version tourne
	EngineFailed   EngineRunState = "failed"
)

// EngineRun est la dernière mise à jour de Docker lancée par Nexora.
type EngineRun struct {
	State   EngineRunState `json:"state"`
	From    string         `json:"from"`
	To      string         `json:"to"`
	At      time.Time      `json:"at"`
	Problem string         `json:"problem"`
	// Before liste les services qui marchaient juste avant.
	Before []string `json:"before"`
	// Missing liste ceux qui ne marchent pas maintenant.
	Missing []string `json:"missing"`
}

// EngineSite dit quelle version de Docker tourne sur un serveur, et laquelle
// peut la remplacer.
type EngineSite struct {
	Installed string `json:"installed"`
	// Offer est la nouvelle version, ou vide si Docker est à jour.
	Offer    string          `json:"offer"`
	Packages []EnginePackage `json:"packages"`
	// Returnable est vrai si l'ancienne version peut revenir après un échec.
	Returnable bool     `json:"returnable"`
	Blocks     []string `json:"blocks"`
	// Alone liste les conteneurs que Docker ne relance pas de lui-même.
	Alone []string `json:"alone"`
	// Updates compte les mises à jour du système, Security celles de sécurité.
	Updates  int        `json:"updates"`
	Security int        `json:"security"`
	Reboot   bool       `json:"reboot"`
	Checked  time.Time  `json:"checked"`
	Last     *EngineRun `json:"last,omitempty"`
}

// EngineOrder reprend ce que l'utilisateur a confirmé : si l'offre a changé
// depuis, rien ne part.
type EngineOrder struct {
	Packages []EnginePackage `json:"packages" minItems:"1" maxItems:"20"`
	Before   []string        `json:"before,omitempty"`
}

// EngineWait borne la lecture des dépôts et le téléchargement des paquets.
const EngineWait = 8 * time.Minute

type EngineKeeper interface {
	// Engine examine Docker. fresh interroge les dépôts sans attendre.
	Engine(ctx context.Context, fresh bool) (EngineSite, error)
	// UpgradeEngine lance la mise à jour, qui se poursuit sans Nexora.
	UpgradeEngine(ctx context.Context, o EngineOrder) error
}
