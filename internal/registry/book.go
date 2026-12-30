package registry

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

// Book garde les identifiants des registres privés, chiffrés.
type Book struct {
	Store *store.Store
	Seal  *auth.Sealer
}

// Entry est un registre enregistré. Son mot de passe ne ressort jamais.
type Entry struct {
	Host     string    `json:"host"`
	Username string    `json:"username"`
	Created  time.Time `json:"createdAt"`
}

var validHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

func (b *Book) List(ctx context.Context) ([]Entry, error) {
	rows, err := b.Store.ListRegistries(ctx)
	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		out = append(out, Entry{r.Host, r.Username, time.Unix(r.CreatedAt, 0)})
	}
	return out, err
}

// Clean ramène une adresse collée depuis un navigateur au nom du registre.
func Clean(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	host, _, _ = strings.Cut(host, "/")
	switch host {
	case "", "hub.docker.com", "index.docker.io", hubHost, "www.docker.com":
		return Hub
	}
	return host
}

func (b *Book) Save(ctx context.Context, a core.RegistryAuth) error {
	if !validHost.MatchString(a.Host) || (a.Host != Hub && !strings.ContainsAny(a.Host, ".:")) {
		return core.Refusal("L'adresse du registre ressemble à « ghcr.io » ou « registre.exemple.fr ».")
	}
	return b.Store.SaveRegistry(ctx, db.SaveRegistryParams{
		Host: a.Host, Username: a.Username, PasswordSealed: b.Seal.Seal([]byte(a.Password), "registry:"+a.Host), CreatedAt: time.Now().Unix(),
	})
}

func (b *Book) Delete(ctx context.Context, host string) error {
	n, err := b.Store.DeleteRegistry(ctx, host)
	if err == nil && n == 0 {
		return core.ErrNotFound
	}
	return err
}

// For renvoie les identifiants à utiliser pour une image, ou nil.
func (b *Book) For(ctx context.Context, image string) (*core.RegistryAuth, error) {
	host, err := HostOf(image)
	if err != nil {
		return nil, err
	}
	a, err := b.Of(ctx, host)
	if errors.Is(err, core.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Of ouvre les identifiants d'un registre enregistré.
func (b *Book) Of(ctx context.Context, host string) (core.RegistryAuth, error) {
	row, err := b.Store.GetRegistry(ctx, host)
	if errors.Is(err, sql.ErrNoRows) {
		return core.RegistryAuth{}, core.ErrNotFound
	}
	if err != nil {
		return core.RegistryAuth{}, err
	}
	pass, err := b.Seal.Open(row.PasswordSealed, "registry:"+host)
	return core.RegistryAuth{Host: host, Username: row.Username, Password: string(pass)}, err
}
