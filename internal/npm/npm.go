// Package npm parle à un Nginx Proxy Manager, où qu'il tourne : l'appelant
// fournit seulement de quoi lancer un programme dans son conteneur.
package npm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// Limit borne ce qu'un programme lancé dans NPM peut répondre.
const Limit = 16 << 20

// Run lance un programme node dans le conteneur de NPM. La demande arrive par
// l'entrée standard, sur une ligne : un mot de passe passé en argument serait
// visible dans la liste des processus.
type Run func(ctx context.Context, script string, line []byte) ([]byte, error)

// API est un NPM joignable. Nexora n'a besoin d'aucun réseau commun avec lui,
// et son port d'administration peut rester fermé.
type API struct {
	Run   Run
	Token string
}

// ask lit la demande : une ligne, car tous les orchestrateurs ne savent pas
// fermer l'entrée d'un programme.
const ask = `
let text = ''
process.stdin.on('data', (d) => {
  text += d
  if (!text.endsWith('\n')) return
  process.stdin.destroy()
  answer(JSON.parse(text), (out) => process.stdout.write(JSON.stringify(out)))
})
`

const call = ask + `
const http = require('node:http')
function answer(q, done) {
  const body = q.body ? JSON.stringify(q.body) : ''
  const headers = { 'content-type': 'application/json', 'content-length': Buffer.byteLength(body) }
  if (q.token) headers.authorization = 'Bearer ' + q.token
  http
    .request({ host: '127.0.0.1', port: process.env.NPM_ADMIN_PORT || 81, method: q.method, path: '/api' + q.path, headers }, (r) => {
      let out = ''
      r.setEncoding('utf8').on('data', (d) => (out += d)).on('end', () => done({ status: r.statusCode, body: out }))
    })
    .on('error', () => done({ status: 0, body: '' }))
    .end(body)
}
`

func (a API) run(ctx context.Context, script string, in, out any) error {
	line, err := json.Marshal(in)
	if err != nil {
		return err
	}
	raw, err := a.Run(ctx, script, append(line, '\n'))
	if err != nil {
		return fmt.Errorf("parler à NPM : %w", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("réponse de NPM illisible : %w", err)
	}
	return nil
}

// do envoie une demande et lit la réponse dans T.
func do[T any](ctx context.Context, a API, method, path string, body any) (T, error) {
	var out T
	var res struct {
		Status int
		Body   string
	}
	if err := a.run(ctx, call, map[string]any{"method": method, "path": path, "token": a.Token, "body": body}, &res); err != nil {
		return out, err
	}
	if res.Status < 200 || res.Status > 299 {
		return out, problem(res.Status, res.Body, a.Token != "")
	}
	return out, json.Unmarshal([]byte(res.Body), &out)
}

// problem traduit un refus de NPM.
func problem(status int, body string, signed bool) error {
	var p struct{ Error struct{ Message string } }
	_ = json.Unmarshal([]byte(body), &p)
	msg := p.Error.Message
	low := strings.ToLower(msg)
	switch {
	case status == 0, status == http.StatusBadGateway: // nginx démarre avant le reste de NPM
		return core.ErrNPMAsleep
	case strings.HasPrefix(low, "too many login"):
		return core.Refusal("NPM a reçu trop d'essais de connexion. Attendez une minute.")
	case strings.Contains(low, "invalid email or password"):
		return core.Refusal("NPM refuse cette adresse ou ce mot de passe.")
	case strings.Contains(low, "invalid verification code"), !signed && strings.Contains(low, "/code"):
		return core.Refusal("NPM refuse ce code à 6 chiffres.")
	case signed && (status == http.StatusUnauthorized || strings.HasPrefix(low, "token ") || strings.HasPrefix(low, "jwt ") || strings.HasPrefix(low, "invalid ") || low == "empty token"):
		return core.ErrLogin
	case status == http.StatusForbidden:
		return core.Refusal("Ce compte NPM n'a pas le droit de faire cela.")
	case strings.HasSuffix(low, "is already in use"):
		return core.Refusal(strings.TrimSuffix(msg, " is already in use") + " est déjà utilisé dans NPM.")
	case msg == "" || msg == "Internal Error":
		slog.Warn("refus de NPM", "code", status)
		return core.Refusal("NPM a rencontré une erreur. Le détail est dans ses logs.")
	}
	return core.Refusal("NPM a refusé : " + msg)
}

// Login échange un compte contre un accès.
func (a API) Login(ctx context.Context, l core.NPMLogin) (core.NPMAccess, error) {
	type grant struct {
		Token     string
		Requires  bool   `json:"requires_2fa"`
		Challenge string `json:"challenge_token"`
	}
	g, err := do[grant](ctx, a, "POST", "/tokens", map[string]string{"identity": l.Identity, "secret": l.Secret})
	if err == nil && g.Requires {
		if l.Code == "" {
			return core.NPMAccess{NeedCode: true}, nil
		}
		g, err = do[grant](ctx, a, "POST", "/tokens/2fa", map[string]string{"challenge_token": g.Challenge, "code": l.Code})
	}
	if err == nil && g.Token == "" {
		err = errors.New("NPM n'a pas donné d'accès")
	}
	return core.NPMAccess{Token: g.Token}, err
}

type host struct {
	ID          int
	Names       []string `json:"domain_names"`
	Host        string   `json:"forward_host"`
	Port        int      `json:"forward_port"`
	Scheme      string   `json:"forward_scheme"`
	Certificate int      `json:"certificate_id"`
	List        int      `json:"access_list_id"`
	Enabled     flag
	Forced      flag `json:"ssl_forced"`
	HSTS        flag `json:"hsts_enabled"`
	Websocket   flag `json:"allow_websocket_upgrade"`
	Meta        struct {
		Online *bool  `json:"nginx_online"`
		Err    string `json:"nginx_err"`
	}
	Advanced  string `json:"advanced_config"`
	Locations []struct {
		Path     string
		Host     string `json:"forward_host"`
		Port     int    `json:"forward_port"`
		Advanced string `json:"advanced_config"`
	}
}

// flag vaut true ou 1 selon la version de NPM.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	*f = string(b) == "true" || string(b) == "1"
	return nil
}

// Domains ne garde des certificats que ce qui s'affiche : NPM y joint parfois
// l'accès au fournisseur de DNS.
func (a API) Domains(ctx context.Context) (core.NPMState, error) {
	out := core.NPMState{Domains: core.Domains{Domains: []core.Domain{}, Certificates: []core.Certificate{}, Lists: []core.AccessList{}, Streams: []core.Stream{}}}
	// Demander un nouvel accès à chaque lecture évite de se reconnecter
	// chaque jour.
	fresh, err := do[struct{ Token string }](ctx, a, "GET", "/tokens", nil)
	if err != nil {
		return out, err
	}
	out.Token = cmp.Or(fresh.Token, a.Token)
	hosts, err := do[[]host](ctx, a, "GET", "/nginx/proxy-hosts", nil)
	if err != nil {
		return out, err
	}
	for _, h := range hosts {
		d := core.Domain{ID: h.ID, Names: h.Names, Host: h.Host, Port: h.Port, Scheme: h.Scheme, Certificate: h.Certificate, List: h.List, Enabled: bool(h.Enabled),
			DomainOptions: core.DomainOptions{Forced: bool(h.Forced), HSTS: bool(h.HSTS), Websocket: bool(h.Websocket)}}
		d.Paths, d.Aside = hidden("", h.Advanced), asideOf(h.Advanced)
		for _, l := range h.Locations {
			at, _, _ := strings.Cut(l.Host, "/")
			d.Paths = append(append(d.Paths, core.DomainPath{Path: l.Path, Host: at, Port: l.Port}), hidden(l.Path, l.Advanced)...)
		}
		if h.Meta.Online != nil && !*h.Meta.Online {
			d.Error = cmp.Or(h.Meta.Err, "nginx refuse la configuration de ce domaine.")
		}
		out.Domains.Domains = append(out.Domains.Domains, d)
	}
	certs, err := do[[]struct {
		ID       int
		Provider string
		Label    string   `json:"nice_name"`
		Names    []string `json:"domain_names"`
		Expires  string   `json:"expires_on"`
	}](ctx, a, "GET", "/nginx/certificates", nil)
	if err != nil {
		return out, err
	}
	for _, c := range certs {
		x := core.Certificate{ID: c.ID, Names: c.Names, Label: c.Label, Provider: c.Provider, Expires: when(c.Expires)}
		if x.Names == nil {
			x.Names = []string{}
		}
		out.Certificates = append(out.Certificates, x)
	}
	flows, err := do[[]struct {
		ID      int
		Port    int    `json:"incoming_port"`
		Host    string `json:"forwarding_host"`
		Target  int    `json:"forwarding_port"`
		TCP     flag   `json:"tcp_forwarding"`
		UDP     flag   `json:"udp_forwarding"`
		Enabled flag
	}](ctx, a, "GET", "/nginx/streams", nil)
	var refusal core.Refusal
	if err != nil && !errors.As(err, &refusal) { // un compte limité peut ne pas les voir
		return out, err
	}
	for _, x := range flows {
		out.Streams = append(out.Streams, core.Stream{ID: x.ID, Port: x.Port, Host: x.Host, Target: x.Target, TCP: bool(x.TCP), UDP: bool(x.UDP), Enabled: bool(x.Enabled)})
	}
	lists, err := do[[]core.AccessList](ctx, a, "GET", "/nginx/access-lists", nil)
	if err != nil && !errors.As(err, &refusal) {
		return out, err
	}
	out.Lists = append(out.Lists, lists...)
	return out, nil
}

func when(s string) time.Time {
	for _, layout := range []string{time.RFC3339, time.DateTime} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// SaveDomain demande d'abord le certificat : s'il est refusé, rien ne change et
// le service n'est pas exposé sans HTTPS.
func (a API) Save(ctx context.Context, o core.DomainOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	hosts, err := do[[]host](ctx, a, "GET", "/nginx/proxy-hosts", nil)
	if err != nil {
		return err
	}
	if o.ID != 0 && !slices.ContainsFunc(hosts, func(h host) bool { return h.ID == o.ID }) {
		return core.ErrNotFound
	}
	for _, h := range hosts {
		if h.ID == o.ID {
			continue
		}
		for _, n := range h.Names {
			if slices.Contains(o.Names, strings.ToLower(n)) {
				return core.Refusal(n + " est déjà utilisé dans NPM.")
			}
		}
	}
	cert := o.Certificate
	if cert == core.NewCertificate {
		if cert, err = a.certificate(ctx, o.Names); err != nil {
			return err
		}
	}
	secured := cert > 0
	fields := map[string]any{
		"domain_names": o.Names, "forward_scheme": o.Scheme, "forward_port": o.Port, "access_list_id": o.List,
		"certificate_id": cert, "ssl_forced": secured && o.Forced, "hsts_enabled": secured && o.Forced && o.HSTS,
		"allow_websocket_upgrade": o.Websocket,
	}
	if o.Host != "" {
		fields["forward_host"] = o.Host
	}
	method, path := "PUT", "/nginx/proxy-hosts/"+strconv.Itoa(o.ID)
	if o.ID == 0 {
		method, path = "POST", "/nginx/proxy-hosts"
		maps.Copy(fields, map[string]any{
			"http2_support": secured, "hsts_subdomains": false, "block_exploits": true, "caching_enabled": false,
			"advanced_config": "", "meta": map[string]any{}, "locations": []any{},
		})
	}
	_, err = do[struct{ ID int }](ctx, a, method, path, fields)
	if err != nil && o.Certificate == core.NewCertificate {
		// Un certificat tout juste créé ne doit pas rester sans usage.
		if _, derr := do[bool](context.WithoutCancel(ctx), a, "DELETE", "/nginx/certificates/"+strconv.Itoa(cert), nil); derr != nil {
			slog.Warn("retirer le certificat inutilisé", "erreur", derr)
		}
	}
	return err
}

// certificate demande un certificat Let's Encrypt.
func (a API) certificate(ctx context.Context, names []string) (int, error) {
	for _, n := range names {
		look, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := net.DefaultResolver.LookupHost(look, n)
		cancel()
		// Let's Encrypt limite le nombre d'échecs : mieux vaut s'arrêter avant.
		var missing *net.DNSError
		if errors.As(err, &missing) && missing.IsNotFound {
			return 0, core.Refusal(n + " n'existe pas encore dans le DNS. Faites-le pointer vers ce serveur chez votre fournisseur, puis réessayez.")
		}
	}
	about, err := do[struct{ Version struct{ Major, Minor int } }](ctx, a, "GET", "/", nil)
	if err != nil {
		return 0, err
	}
	meta := map[string]any{"dns_challenge": false}
	if v := about.Version; v.Major == 2 && v.Minor < 13 {
		me, err := do[struct{ Email string }](ctx, a, "GET", "/users/me", nil)
		if err != nil {
			return 0, err
		}
		meta["letsencrypt_email"], meta["letsencrypt_agree"] = me.Email, true
	}
	made, err := do[struct{ ID int }](ctx, a, "POST", "/nginx/certificates", map[string]any{"provider": "letsencrypt", "domain_names": names, "meta": meta})
	var refusal core.Refusal
	if errors.As(err, &refusal) {
		return 0, core.Refusal("Le certificat n'a pas été obtenu, rien n'a donc été changé. " + certificateHelp(refusal.Error()))
	}
	return made.ID, err
}

func certificateHelp(msg string) string {
	switch {
	case strings.Contains(msg, "rate limit"):
		return "Let's Encrypt limite le nombre d'essais. Attendez avant de recommencer."
	case strings.Contains(msg, "could not look up"):
		return "Let's Encrypt ne trouve pas ce domaine dans le DNS."
	case strings.Contains(msg, "could not reach"):
		return "Let's Encrypt n'a pas pu joindre ce serveur sur le port 80. Vérifiez que le domaine pointe vers lui et que ce port est ouvert."
	}
	// Certbot commence par ses avertissements, la raison vient après.
	if _, reason, ok := strings.Cut(msg, "An unexpected error occurred:"); ok {
		msg = strings.TrimSpace(reason)
	}
	return "Raison donnée par NPM : " + strings.TrimPrefix(msg, "NPM a refusé : ")
}

func (a API) Switch(ctx context.Context, id int, on bool) error {
	action := "/disable"
	if on {
		action = "/enable"
	}
	_, err := do[any](ctx, a, "POST", "/nginx/proxy-hosts/"+strconv.Itoa(id)+action, nil)
	return err
}

func (a API) Drop(ctx context.Context, id int) error {
	_, err := do[any](ctx, a, "DELETE", "/nginx/proxy-hosts/"+strconv.Itoa(id), nil)
	return err
}
