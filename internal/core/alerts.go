package core

import (
	"context"
	"time"
)

// Notice est un message à publier sur Discord.
type Notice struct {
	Title string    `json:"title"`
	Text  string    `json:"text"`
	Tone  Tone      `json:"tone"`
	At    time.Time `json:"at"`
}

type Tone string

const (
	ToneBad  Tone = "bad"
	ToneWarn Tone = "warn"
	ToneGood Tone = "good"
)

// Post envoie des messages à un webhook. L'adresse suffit pour publier dans le
// salon : elle se traite comme un mot de passe.
type Post struct {
	Webhook string   `json:"webhook"`
	Notices []Notice `json:"notices"`
}

// Posted est la réponse de Discord. Sans Problem, le message est arrivé.
type Posted struct {
	Problem string `json:"problem"`
	// Final est vrai si réessayer ne sert à rien : l'adresse n'est plus valable.
	Final bool `json:"final"`
	// Wait est le nombre de secondes que Discord demande d'attendre.
	Wait int `json:"wait"`
}

type Messenger interface {
	Post(ctx context.Context, p Post) (Posted, error)
}

// Beat est un signe de vie envoyé à un service extérieur.
type Beat struct {
	Address string `json:"address"`
}

type Beaten struct {
	Problem string `json:"problem"`
}

type Beater interface {
	Beat(ctx context.Context, b Beat) (Beaten, error)
}
