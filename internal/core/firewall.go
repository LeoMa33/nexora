package core

import (
	"context"
	"time"
)

// PortRef désigne un port du serveur.
type PortRef struct {
	Port     int    `json:"port" minimum:"1" maximum:"65535"`
	Protocol string `json:"protocol" enum:"tcp,udp"`
}

// OpenPort est un port où quelque chose écoute pour l'extérieur.
type OpenPort struct {
	PortRef
	Program string `json:"program"` // vide si le noyau écoute lui-même
	Docker  bool   `json:"docker"`
	// SSH est vrai si ce port mène à SSH : il ne peut pas être fermé.
	SSH bool `json:"ssh"`
}

// Firewall est l'état du pare-feu d'un serveur.
type Firewall struct {
	Active     bool       `json:"active"`
	Ports      []OpenPort `json:"ports"`
	Closed     []PortRef  `json:"closed"`
	Interfaces []string   `json:"interfaces"` // celles qui mènent à Internet
	// Trial est l'heure où un changement non confirmé sera annulé.
	Trial *time.Time `json:"trial,omitempty"`
	// Undone est l'heure de la dernière annulation faute de confirmation.
	Undone  *time.Time `json:"undone,omitempty"`
	Problem string     `json:"problem"`
}

type FirewallOrder struct {
	Closed []PortRef `json:"closed" maxItems:"200"`
}

type FirewallAction string

const (
	FirewallSet  FirewallAction = "set"
	FirewallKeep FirewallAction = "keep"
	FirewallOn   FirewallAction = "on"
	FirewallOff  FirewallAction = "off"
)

// FirewallKeeper règle le pare-feu du serveur où il tourne.
type FirewallKeeper interface {
	Firewall(ctx context.Context) (Firewall, error)
	// TurnFirewall active ou retire le pare-feu, change ses règles, ou confirme
	// le dernier changement, qui s'annule sinon tout seul.
	TurnFirewall(ctx context.Context, a FirewallAction, o FirewallOrder) error
}
