// Package kubelink garde l'accès au cluster Kubernetes et le redonne à l'agent
// quand il redémarre : l'agent, lui, ne l'écrit nulle part.
package kubelink

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/k3s"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	setting = "kubernetes"
	every   = 5 * time.Second
	retry   = 30 * time.Second
)

// saved est ce qui est gardé, chiffré.
type saved struct {
	Access core.KubeAccess `json:"access"`
	// Ours est vrai si Nexora a installé ce cluster.
	Ours bool `json:"ours"`
}

type Keeper struct {
	Store *store.Store
	Seal  *auth.Sealer
	Infra *state.Store

	mu sync.Mutex // un changement à la fois
}

// KubeLink décrit la liaison pour la page « Orchestrateurs ».
type KubeLink struct {
	Linked  bool      `json:"linked"`
	Ours    bool      `json:"ours"`
	Address string    `json:"address"`
	Online  bool      `json:"online"`
	Problem string    `json:"problem"`
	SeenAt  time.Time `json:"seenAt"`
	Version string    `json:"version"`
	// Offer est la version vers laquelle Nexora peut mettre ce cluster à jour, ou vide.
	Offer  string          `json:"offer"`
	Nodes  []core.KubeNode `json:"nodes"`
	System []core.KubePart `json:"system"`
}

func (k *Keeper) load(ctx context.Context) (*saved, error) {
	raw, err := k.Store.GetSetting(ctx, setting)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := k.Seal.Open(raw, setting)
	if err != nil {
		return nil, err
	}
	var s saved
	return &s, json.Unmarshal(plain, &s)
}

func (k *Keeper) keep(ctx context.Context, s saved) error {
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: setting, Value: k.Seal.Seal(plain, setting)})
}

func (k *Keeper) Status(ctx context.Context) (KubeLink, error) {
	out := KubeLink{Nodes: []core.KubeNode{}, System: []core.KubePart{}}
	s, err := k.load(ctx)
	if err != nil || s == nil {
		return out, err
	}
	out.Linked, out.Ours, out.Address = true, s.Ours, s.Access.Address
	last, problem := k.Infra.Kube()
	out.Problem, out.Online = problem, problem == "" && last != nil
	if last != nil {
		if s.Ours && last.Version != "" && last.Version != k3s.Version {
			out.Offer = k3s.Version
		}
		out.SeenAt, out.Version, out.Nodes, out.System = last.SeenAt, last.Version, last.Nodes, last.System
	}
	return out, nil
}

// Run redonne l'accès à l'agent chaque fois qu'il l'a perdu.
func (k *Keeper) Run(ctx context.Context) {
	var next time.Time
	for {
		k.mu.Lock()
		s, err := k.load(ctx)
		if err != nil {
			slog.Error("lire l'accès à Kubernetes", "erreur", err)
		}
		if err == nil {
			k.Infra.WantKube(s != nil)
		}
		if s != nil && k.Infra.KubeLost() && time.Now().After(next) {
			call, cancel := context.WithTimeout(ctx, 20*time.Second)
			if err := k.Infra.LinkKube(call, s.Access); err != nil && ctx.Err() == nil {
				next = time.Now().Add(retry)
			}
			cancel()
		}
		k.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Turn installe K3s, le met à jour ou le retire.
func (k *Keeper) Turn(ctx context.Context, a core.KubeAction) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	s, err := k.load(ctx)
	if err != nil {
		return err
	}
	fresh := a == core.KubeInstall || a == core.KubeAdopt
	if fresh && s != nil {
		return core.Refusal("Nexora est déjà relié à un cluster Kubernetes. Déliez-le d'abord.")
	}
	if a == core.KubeRemove {
		// Effacé d'abord : un cluster en cours de retrait n'est pas une panne.
		k.Infra.WantKube(false)
	}
	access, err := k.Infra.TurnKube(ctx, a)
	if err != nil {
		k.Infra.WantKube(s != nil)
		return err
	}
	switch {
	case fresh:
		return k.connect(ctx, saved{access, access.Ours})
	case a == core.KubeRemove && s != nil && s.Ours:
		return k.Store.DeleteSetting(ctx, setting)
	}
	return nil
}

// Open règle les ports publics d'un cluster installé par Nexora.
func (k *Keeper) Open(ctx context.Context, p core.KubePorts) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.Infra.SetKubePorts(ctx, p)
}

// Link relie un cluster décrit par un fichier kubeconfig.
func (k *Keeper) Link(ctx context.Context, text string) error {
	a, err := Parse(text)
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.connect(ctx, saved{a, false})
}

func (k *Keeper) connect(ctx context.Context, s saved) error {
	if err := k.Infra.LinkKube(ctx, s.Access); err != nil {
		return err
	}
	if err := k.keep(ctx, s); err != nil {
		return err
	}
	k.Infra.WantKube(true)
	return nil
}

// Unlink oublie l'accès. Le cluster continue de tourner.
func (k *Keeper) Unlink(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.Store.DeleteSetting(ctx, setting); err != nil {
		return err
	}
	k.Infra.WantKube(false)
	return k.Infra.UnlinkKube(ctx)
}

type config struct {
	Current  string `yaml:"current-context"`
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster string `yaml:"cluster"`
			User    string `yaml:"user"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
			CA     string `yaml:"certificate-authority-data"`
			CAFile string `yaml:"certificate-authority"`
			Name   string `yaml:"tls-server-name"`
			Skip   bool   `yaml:"insecure-skip-tls-verify"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Token string `yaml:"token"`
			Cert  string `yaml:"client-certificate-data"`
			Key   string `yaml:"client-key-data"`
		} `yaml:"user"`
	} `yaml:"users"`
}

// Parse lit un kubeconfig. Un accès qui dépend d'un programme ou d'un fichier
// de votre ordinateur est refusé : Nexora ne pourrait pas s'en servir.
func Parse(text string) (core.KubeAccess, error) {
	var c config
	var out core.KubeAccess
	if err := yaml.Unmarshal([]byte(text), &c); err != nil || len(c.Clusters) == 0 {
		return out, core.Refusal("Ce texte n'est pas un fichier kubeconfig.")
	}
	cluster, user := c.Clusters[0].Name, ""
	if len(c.Users) > 0 {
		user = c.Users[0].Name
	}
	for i, x := range c.Contexts {
		if x.Name == c.Current || (c.Current == "" && i == 0) {
			cluster, user = x.Context.Cluster, x.Context.User
		}
	}
	found := false
	for _, x := range c.Clusters {
		if x.Name != cluster {
			continue
		}
		found = true
		u, err := url.Parse(x.Cluster.Server)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" {
			return out, core.Refusal("L'adresse du cluster doit ressembler à « https://203.0.113.10:6443 ».")
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		out.Address, out.Name = net.JoinHostPort(u.Hostname(), port), x.Cluster.Name
		switch {
		case x.Cluster.Skip:
			return out, core.Refusal("Ce fichier demande de ne pas vérifier le certificat du cluster. Nexora le refuse : ajoutez « certificate-authority-data ».")
		case x.Cluster.CAFile != "" && x.Cluster.CA == "":
			return out, core.Refusal("Ce fichier renvoie à un certificat gardé sur votre ordinateur. Obtenez une version complète avec « kubectl config view --raw --flatten --minify ».")
		}
		if out.CA, err = base64.StdEncoding.DecodeString(x.Cluster.CA); err != nil {
			return out, core.Refusal("Le certificat du cluster est illisible dans ce fichier.")
		}
	}
	if !found {
		return out, core.Refusal("Ce fichier ne décrit pas le cluster de son contexte actif.")
	}
	for _, x := range c.Users {
		if x.Name != user {
			continue
		}
		out.Token = x.User.Token
		cert, err1 := base64.StdEncoding.DecodeString(x.User.Cert)
		key, err2 := base64.StdEncoding.DecodeString(x.User.Key)
		if err1 != nil || err2 != nil {
			return out, core.Refusal("Le certificat de l'utilisateur est illisible dans ce fichier.")
		}
		out.Cert, out.Key = cert, key
	}
	if out.Token == "" && (len(out.Cert) == 0 || len(out.Key) == 0) {
		return out, core.Refusal("Ce fichier ne contient ni jeton ni certificat d'utilisateur. Un accès qui passe par un programme (exec) ou un fichier de votre ordinateur ne marche pas depuis Nexora : créez un compte de service et son jeton.")
	}
	return out, nil
}
