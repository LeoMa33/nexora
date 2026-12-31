package core

import (
	"context"
	"time"
)

// Observer mesure les échanges réels entre les services, sans les modifier.
type Observer interface {
	// Sensor dit où en est la mesure sur ce serveur.
	Sensor(ctx context.Context) (Sensor, error)
	// TurnSensor la démarre ou l'arrête.
	TurnSensor(ctx context.Context, on bool) error
	// Traffic suit ce qui est mesuré, jusqu'à la fin de ctx.
	Traffic(ctx context.Context, emit func(Traffic) error) error
}

type Sensor struct {
	On      bool   `json:"on"`
	Problem string `json:"problem"`
}

// Traffic est ce qui s'est passé depuis l'envoi précédent. Un service vide
// désigne l'extérieur.
type Traffic struct {
	At       time.Time `json:"at"`
	Seconds  float64   `json:"seconds"`
	Flows    []Flow    `json:"flows"`
	Requests []Request `json:"requests"`
	// Kept est la part des requêtes gardées en détail, de 0 à 1.
	Kept float64 `json:"kept"`
	// Lost compte les paquets que le noyau n'a pas pu transmettre à la mesure.
	Lost int `json:"lost"`
}

// Protocol est ce que la mesure a reconnu dans un échange.
type Protocol string

const (
	ProtoHTTP     Protocol = "http"
	ProtoPostgres Protocol = "postgres"
	ProtoMySQL    Protocol = "mysql"
	ProtoRedis    Protocol = "redis"
	ProtoOther    Protocol = "" // chiffré, ou inconnu : seuls les octets comptent
)

// Flow compte les échanges d'un service vers un autre.
type Flow struct {
	From string `json:"from"`
	To   string `json:"to"`
	Port int    `json:"port"`
	// Host est l'adresse extérieure appelée, quand To est vide.
	Host     string   `json:"host,omitempty"`
	Protocol Protocol `json:"protocol" enum:"http,postgres,mysql,redis,"`
	Opened   int      `json:"opened"`   // connexions
	Sent     int64    `json:"sent"`     // octets du premier vers le second
	Received int64    `json:"received"` // octets en réponse
	Requests int      `json:"requests"`
	Errors   int      `json:"errors"`
	// Public compte les requêtes relayées pour des visiteurs.
	Public int `json:"public,omitempty"`
	// Delays répartit les durées : la case i compte celles sous 2^i ms.
	Delays []int `json:"delays,omitempty"`
}

// DelaySlots est le nombre de cases de Flow.Delays ; la dernière reçoit aussi
// tout ce qui a duré plus longtemps.
const DelaySlots = 17

// Request est une requête gardée en détail. Son texte ne contient jamais de
// valeur : ni paramètre d'adresse, ni donnée d'une requête SQL.
type Request struct {
	ID     string `json:"id"`
	Parent string `json:"parent,omitempty"`
	// Guess est vrai si le parent est le plus probable, sans certitude.
	Guess    bool      `json:"guess,omitempty"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Port     int       `json:"port"`
	Protocol Protocol  `json:"protocol" enum:"http,postgres,mysql,redis"`
	Method   string    `json:"method"`
	Path     string    `json:"path"`
	Host     string    `json:"host,omitempty"`
	Code     int       `json:"code"`
	Failed   bool      `json:"failed,omitempty"`
	At       time.Time `json:"at"`
	Took     float64   `json:"took"` // en millisecondes
	// Public est vrai si elle a été relayée pour un visiteur d'Internet.
	Public bool `json:"public,omitempty"`
}
