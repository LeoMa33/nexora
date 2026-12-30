// Package pulse signale à un service extérieur que Nexora et Docker répondent.
// Quand le signal cesse, c'est ce service qui prévient : le serveur, lui, ne
// pourrait plus.
package pulse

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyPulse = "pulse"
	// Every est dit à l'écran : le service extérieur doit attendre plus longtemps.
	Every = 5 * time.Minute
)

// Check refuse une adresse qui ne serait pas celle d'un service extérieur.
func Check(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, core.Refusal("L'adresse du signal commence par « https:// ».")
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() == "localhost" || ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return nil, core.Refusal("Cette adresse est celle de votre propre réseau. Le signal doit partir vers un service extérieur.")
	}
	return u, nil
}

// Send appelle l'adresse et dit ce qui n'a pas marché.
func Send(ctx context.Context, c *http.Client, address string) string {
	u, err := Check(address)
	if err != nil {
		return err.Error()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "L'adresse du signal n'est pas valable."
	}
	req.Header.Set("User-Agent", "nexora")
	res, err := c.Do(req)
	if err != nil {
		return u.Hostname() + " ne répond pas."
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Sprintf("%s a répondu %s.", u.Hostname(), res.Status)
	}
	return ""
}

// Serve répond dans un conteneur jetable, seul à avoir accès à Internet.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var b core.Beat
	if err := json.NewDecoder(in).Decode(&b); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return json.NewEncoder(out).Encode(core.Beaten{Problem: Send(ctx, c, b.Address)})
}

type saved struct {
	Address []byte `json:"address"`
	Host    string `json:"host"`
}

// Pulse ne montre que le nom du service : l'adresse entière suffit à se faire
// passer pour Nexora.
type Pulse struct {
	Host    string     `json:"host"`
	SentAt  *time.Time `json:"sentAt,omitempty"`
	Problem string     `json:"problem"`
}

type Infra interface {
	core.Beater
	View() state.View
}

type Keeper struct {
	Store *store.Store
	Seal  *auth.Sealer
	Infra Infra

	mu   sync.Mutex
	last Pulse
}

func (k *Keeper) load(ctx context.Context) (address, host string, err error) {
	raw, err := k.Store.GetSetting(ctx, keyPulse)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	var s saved
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", "", err
	}
	plain, err := k.Seal.Open(s.Address, keyPulse)
	return string(plain), s.Host, err
}

func (k *Keeper) Report(ctx context.Context) (Pulse, error) {
	_, host, err := k.load(ctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	out := k.last
	if out.Host = host; host == "" {
		out = Pulse{}
	}
	return out, err
}

// Set essaie l'adresse avant de l'enregistrer.
func (k *Keeper) Set(ctx context.Context, address string) error {
	u, err := Check(address)
	if err != nil {
		return err
	}
	if problem := k.beat(ctx, address); problem != "" {
		return core.Refusal(problem)
	}
	raw, err := json.Marshal(saved{Address: k.Seal.Seal([]byte(address), keyPulse), Host: u.Hostname()})
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyPulse, Value: raw})
}

func (k *Keeper) Drop(ctx context.Context) error { return k.Store.DeleteSetting(ctx, keyPulse) }

func (k *Keeper) beat(ctx context.Context, address string) string {
	a, err := k.Infra.Beat(ctx, core.Beat{Address: address})
	if err != nil {
		slog.Warn("envoyer le signal extérieur", "erreur", err)
		a.Problem = "Le signal n'a pas pu partir."
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.last.Problem = a.Problem; a.Problem == "" {
		k.last.SentAt = new(time.Now())
	}
	return a.Problem
}

func (k *Keeper) Loop(ctx context.Context) {
	wait := time.NewTimer(30 * time.Second)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		next := Every
		if problem := k.turn(ctx); problem != "" {
			next = time.Minute // une coupure courte ne doit pas passer pour une panne
		}
		wait.Reset(next)
	}
}

// turn se tait quand Docker ne répond plus : le silence est le signal d'alarme.
func (k *Keeper) turn(ctx context.Context) string {
	address, _, err := k.load(ctx)
	if err != nil {
		slog.Error("lire le signal extérieur", "erreur", err)
		return ""
	}
	if v := k.Infra.View(); address == "" || !v.Ready || !v.Online {
		return ""
	}
	return k.beat(ctx, address)
}
