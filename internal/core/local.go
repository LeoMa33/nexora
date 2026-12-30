package core

import "context"

// Local est un service ouvert sur 127.0.0.1 du serveur, pour le joindre depuis
// un PC par une passerelle SSH.
type Local struct {
	Port    int    `json:"port"`
	Target  int    `json:"target"`
	Service string `json:"service"` // nom complet
	Compose bool   `json:"compose"`
	NodeID  string `json:"nodeId"`
	// Kube est vrai pour un relais ouvert à Kubernetes, et non sur 127.0.0.1.
	Kube    bool   `json:"kube"`
	State   string `json:"state" enum:"ok,starting,failed"`
	Problem string `json:"problem"`
}

const (
	LocalOK       = "ok"
	LocalStarting = "starting"
	LocalFailed   = "failed"
)

// LocalOrder ouvre un accès local à un service. Private retire aussi son port
// public.
type LocalOrder struct {
	Service string `json:"service" pattern:"^[a-z0-9]{10,64}$"`
	Target  int    `json:"target" minimum:"1" maximum:"65535"`
	Port    int    `json:"port" minimum:"1024" maximum:"65535"`
	Private bool   `json:"private"`
	// At remplace 127.0.0.1 pour un relais ouvert à Kubernetes.
	At string `json:"-"`
}

type LocalKeeper interface {
	OpenLocal(ctx context.Context, o LocalOrder) error
	CloseLocal(ctx context.Context, port int) error
}
