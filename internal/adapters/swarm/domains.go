package swarm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// npmCall est exécuté dans le conteneur de NPM pour parler à son API. Nexora
// n'a ainsi besoin d'aucun réseau commun avec NPM, et le port 81 peut rester
// fermé. La demande arrive par l'entrée standard : un mot de passe passé en
// argument serait visible dans la liste des processus.
const npmCall = `
const http = require('node:http')
let text = ''
process.stdin.on('data', (d) => (text += d)).on('end', () => {
  const q = JSON.parse(text)
  const body = q.body ? JSON.stringify(q.body) : ''
  const headers = { 'content-type': 'application/json', 'content-length': Buffer.byteLength(body) }
  if (q.token) headers.authorization = 'Bearer ' + q.token
  const done = (status, body) => process.stdout.write(JSON.stringify({ status, body }))
  http
    .request({ host: '127.0.0.1', port: process.env.NPM_ADMIN_PORT || 81, method: q.method, path: '/api' + q.path, headers }, (r) => {
      let out = ''
      r.setEncoding('utf8').on('data', (d) => (out += d)).on('end', () => done(r.statusCode, out))
    })
    .on('error', () => done(0, ''))
    .end(body)
})
`

const npmLimit = 16 << 20

type npmAPI struct {
	r     *Reader
	id    string // conteneur
	token string
}

// npmOf trouve sur ce serveur le conteneur NPM d'un service.
func (r *Reader) npmOf(ctx context.Context, service, token string) (npmAPI, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return npmAPI{}, err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return npmAPI{}, err
	}
	for _, c := range list.Items {
		if cmp.Or(c.Labels[labelService], composeID(info.Info.Swarm.NodeID, c.Labels)) == service && c.State == container.StateRunning && r.isNPM(ctx, c) {
			return npmAPI{r, c.ID, token}, nil
		}
	}
	return npmAPI{}, core.Refusal("Aucun Nginx Proxy Manager ne tourne pour ce service.")
}

func (a npmAPI) exec(ctx context.Context, input []byte) ([]byte, error) {
	made, err := a.r.docker.ExecCreate(ctx, a.id, client.ExecCreateOptions{
		AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: []string{"node", "-e", npmCall},
	})
	if err != nil {
		return nil, err
	}
	run, err := a.r.docker.ExecAttach(ctx, made.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, err
	}
	defer run.Close()
	// La lecture ne suit pas le contexte : fermer la connexion l'interrompt.
	stop := context.AfterFunc(ctx, run.Close)
	defer stop()
	if _, err := run.Conn.Write(input); err != nil {
		return nil, err
	}
	if err := run.CloseWrite(); err != nil {
		return nil, err
	}
	var out, problem bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &problem, io.LimitReader(run.Reader, npmLimit)); err != nil {
		return nil, cmp.Or(ctx.Err(), err)
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("NPM n'a rien répondu : %.300s", problem.String())
	}
	return out.Bytes(), nil
}

// npmDo envoie une demande et lit la réponse dans T.
func npmDo[T any](ctx context.Context, a npmAPI, method, path string, body any) (T, error) {
	var out T
	in, err := json.Marshal(map[string]any{"method": method, "path": path, "token": a.token, "body": body})
	if err != nil {
		return out, err
	}
	raw, err := a.exec(ctx, in)
	if err != nil {
		return out, fmt.Errorf("parler à NPM : %w", err)
	}
	var res struct {
		Status int
		Body   string
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return out, fmt.Errorf("réponse de NPM illisible : %w", err)
	}
	if res.Status < 200 || res.Status > 299 {
		return out, npmProblem(res.Status, res.Body, a.token != "")
	}
	return out, json.Unmarshal([]byte(res.Body), &out)
}

// npmProblem traduit un refus de NPM.
func npmProblem(status int, body string, signed bool) error {
	var p struct{ Error struct{ Message string } }
	_ = json.Unmarshal([]byte(body), &p)
	msg := p.Error.Message
	low := strings.ToLower(msg)
	switch {
	case status == 0:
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

func (r *Reader) LoginNPM(ctx context.Context, service string, l core.NPMLogin) (core.NPMAccess, error) {
	a, err := r.npmOf(ctx, service, "")
	if err != nil {
		return core.NPMAccess{}, err
	}
	type grant struct {
		Token     string
		Requires  bool   `json:"requires_2fa"`
		Challenge string `json:"challenge_token"`
	}
	g, err := npmDo[grant](ctx, a, "POST", "/tokens", map[string]string{"identity": l.Identity, "secret": l.Secret})
	if err == nil && g.Requires {
		if l.Code == "" {
			return core.NPMAccess{NeedCode: true}, nil
		}
		g, err = npmDo[grant](ctx, a, "POST", "/tokens/2fa", map[string]string{"challenge_token": g.Challenge, "code": l.Code})
	}
	if err == nil && g.Token == "" {
		err = errors.New("NPM n'a pas donné d'accès")
	}
	return core.NPMAccess{Token: g.Token}, err
}

type npmHost struct {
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
}

// flag vaut true ou 1 selon la version de NPM.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	*f = string(b) == "true" || string(b) == "1"
	return nil
}

// Domains ne garde des certificats que ce qui s'affiche : NPM y joint parfois
// l'accès au fournisseur de DNS.
func (r *Reader) Domains(ctx context.Context, service, token string) (core.NPMState, error) {
	out := core.NPMState{Domains: core.Domains{Domains: []core.Domain{}, Certificates: []core.Certificate{}, Lists: []core.AccessList{}}}
	a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return out, err
	}
	// Demander un nouvel accès à chaque lecture évite de se reconnecter
	// chaque jour.
	fresh, err := npmDo[struct{ Token string }](ctx, a, "GET", "/tokens", nil)
	if err != nil {
		return out, err
	}
	out.Token = cmp.Or(fresh.Token, token)
	hosts, err := npmDo[[]npmHost](ctx, a, "GET", "/nginx/proxy-hosts", nil)
	if err != nil {
		return out, err
	}
	for _, h := range hosts {
		d := core.Domain{ID: h.ID, Names: h.Names, Host: h.Host, Port: h.Port, Scheme: h.Scheme, Certificate: h.Certificate, List: h.List, Enabled: bool(h.Enabled),
			DomainOptions: core.DomainOptions{Forced: bool(h.Forced), HSTS: bool(h.HSTS), Websocket: bool(h.Websocket)}}
		if h.Meta.Online != nil && !*h.Meta.Online {
			d.Error = cmp.Or(h.Meta.Err, "nginx refuse la configuration de ce domaine.")
		}
		out.Domains.Domains = append(out.Domains.Domains, d)
	}
	certs, err := npmDo[[]struct {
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
		x := core.Certificate{ID: c.ID, Names: c.Names, Label: c.Label, Provider: c.Provider, Expires: npmTime(c.Expires)}
		if x.Names == nil {
			x.Names = []string{}
		}
		out.Certificates = append(out.Certificates, x)
	}
	lists, err := npmDo[[]core.AccessList](ctx, a, "GET", "/nginx/access-lists", nil)
	var refusal core.Refusal
	if err != nil && !errors.As(err, &refusal) { // un compte limité peut ne pas les voir
		return out, err
	}
	out.Lists = append(out.Lists, lists...)
	return out, nil
}

func npmTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339, time.DateTime} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// SaveDomain demande d'abord le certificat : s'il est refusé, rien ne change et
// le service n'est pas exposé sans HTTPS.
func (r *Reader) SaveDomain(ctx context.Context, service string, o core.DomainOrder) error {
	if err := o.Check(); err != nil {
		return err
	}
	a, err := r.npmOf(ctx, service, o.Token)
	if err != nil {
		return err
	}
	hosts, err := npmDo[[]npmHost](ctx, a, "GET", "/nginx/proxy-hosts", nil)
	if err != nil {
		return err
	}
	if o.ID != 0 && !slices.ContainsFunc(hosts, func(h npmHost) bool { return h.ID == o.ID }) {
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
	_, err = npmDo[struct{ ID int }](ctx, a, method, path, fields)
	if err != nil && o.Certificate == core.NewCertificate {
		// Un certificat tout juste créé ne doit pas rester sans usage.
		if _, derr := npmDo[bool](context.WithoutCancel(ctx), a, "DELETE", "/nginx/certificates/"+strconv.Itoa(cert), nil); derr != nil {
			slog.Warn("retirer le certificat inutilisé", "erreur", derr)
		}
	}
	r.rereadNPM(a.id)
	return err
}

// certificate demande un certificat Let's Encrypt.
func (a npmAPI) certificate(ctx context.Context, names []string) (int, error) {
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
	about, err := npmDo[struct{ Version struct{ Major, Minor int } }](ctx, a, "GET", "/", nil)
	if err != nil {
		return 0, err
	}
	meta := map[string]any{"dns_challenge": false}
	if v := about.Version; v.Major == 2 && v.Minor < 13 {
		me, err := npmDo[struct{ Email string }](ctx, a, "GET", "/users/me", nil)
		if err != nil {
			return 0, err
		}
		meta["letsencrypt_email"], meta["letsencrypt_agree"] = me.Email, true
	}
	made, err := npmDo[struct{ ID int }](ctx, a, "POST", "/nginx/certificates", map[string]any{"provider": "letsencrypt", "domain_names": names, "meta": meta})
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

func (r *Reader) SwitchDomain(ctx context.Context, service, token string, id int, on bool) error {
	a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return err
	}
	action := "/disable"
	if on {
		action = "/enable"
	}
	_, err = npmDo[any](ctx, a, "POST", "/nginx/proxy-hosts/"+strconv.Itoa(id)+action, nil)
	r.rereadNPM(a.id)
	return err
}

func (r *Reader) DropDomain(ctx context.Context, service, token string, id int) error {
	a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return err
	}
	_, err = npmDo[any](ctx, a, "DELETE", "/nginx/proxy-hosts/"+strconv.Itoa(id), nil)
	r.rereadNPM(a.id)
	return err
}

// rereadNPM fait relire les redirections sans attendre.
func (r *Reader) rereadNPM(container string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.npm, container)
}
