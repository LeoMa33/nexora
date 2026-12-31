package core

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrLogin est renvoyé quand NPM n'accepte plus l'accès de Nexora.
var ErrLogin = errors.New("accès à NPM expiré")

// NPMLogin est le compte de NPM. Il sert à obtenir un accès, puis est oublié.
type NPMLogin struct {
	Identity string `json:"identity"`
	Secret   string `json:"secret"`
	Code     string `json:"code"`
}

// NPMAccess est un accès temporaire. NeedCode demande le second facteur.
type NPMAccess struct {
	Token    string `json:"token"`
	NeedCode bool   `json:"needCode"`
}

// Domain est un domaine servi par NPM.
type Domain struct {
	ID    int      `json:"id"`
	Names []string `json:"names"`
	// Host, Port et Scheme disent où NPM envoie les visiteurs.
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Scheme      string `json:"scheme"`
	Certificate int    `json:"certificate"`
	List        int    `json:"list"`
	Enabled     bool   `json:"enabled"`
	DomainOptions
	// Error est la raison pour laquelle NPM ne sert pas ce domaine.
	Error string `json:"error"`
	// Service est rempli si Nexora reconnaît la cible.
	Service string       `json:"service"`
	Paths   []DomainPath `json:"paths"`
	// Aside est rempli si une part des visiteurs va à une nouvelle version.
	Aside *DomainAside `json:"aside,omitempty"`
}

// DomainPath est un chemin d'un domaine servi par une autre cible.
type DomainPath struct {
	Path string `json:"path"`
	Host string `json:"host"`
	Port int    `json:"port"`
	// Written est vrai si la cible est écrite à la main dans les réglages avancés.
	Written bool   `json:"written"`
	Service string `json:"service"`
}

// Stream est un port que NPM transmet tel quel, sans regarder le domaine.
type Stream struct {
	ID      int    `json:"id"`
	Port    int    `json:"port"` // écouté par NPM
	Host    string `json:"host"`
	Target  int    `json:"target"`
	TCP     bool   `json:"tcp"`
	UDP     bool   `json:"udp"`
	Enabled bool   `json:"enabled"`
	Service string `json:"service"`
}

// DomainOptions sont les réglages de confort et de sécurité d'un domaine.
type DomainOptions struct {
	// Forced renvoie http vers https.
	Forced bool `json:"forced"`
	// HSTS interdit aux navigateurs de revenir en http.
	HSTS      bool `json:"hsts"`
	Websocket bool `json:"websocket"`
}

type Certificate struct {
	ID       int       `json:"id"`
	Names    []string  `json:"names"`
	Label    string    `json:"label"`
	Provider string    `json:"provider"`
	Expires  time.Time `json:"expires"`
}

type AccessList struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Domains struct {
	Domains      []Domain      `json:"domains"`
	Certificates []Certificate `json:"certificates"`
	Lists        []AccessList  `json:"lists"`
	Streams      []Stream      `json:"streams"`
}

// NPMState accompagne la lecture d'un accès renouvelé.
type NPMState struct {
	Domains
	Token string `json:"token"`
}

// CertificateWait laisse à Let's Encrypt le temps de répondre.
const CertificateWait = 4 * time.Minute

// NewCertificate demande un certificat à Let's Encrypt.
const NewCertificate = -1

// DomainOrder crée un domaine, ou modifie celui que ID désigne. Host est choisi
// par Nexora parmi les noms que NPM peut joindre. Vide, il ne change pas.
type DomainOrder struct {
	ID          int      `json:"id"`
	Token       string   `json:"token"`
	Names       []string `json:"names"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Scheme      string   `json:"scheme"`
	Certificate int      `json:"certificate"` // 0 : sans HTTPS
	List        int      `json:"list"`
	DomainOptions
}

// ErrNPMAsleep dit que NPM tourne sans encore répondre.
const ErrNPMAsleep = Refusal("NPM ne répond pas encore. Réessayez dans un instant.")

// DomainKeeper règle les domaines d'un Nginx Proxy Manager.
type DomainKeeper interface {
	LoginNPM(ctx context.Context, service string, l NPMLogin) (NPMAccess, error)
	Domains(ctx context.Context, service, token string) (NPMState, error)
	SaveDomain(ctx context.Context, service string, o DomainOrder) error
	SwitchDomain(ctx context.Context, service, token string, id int, on bool) error
	DropDomain(ctx context.Context, service, token string, id int) error
	// SplitDomain partage les visiteurs d'un domaine entre deux versions.
	SplitDomain(ctx context.Context, service string, o SplitOrder) error
}

// Site est une page à contrôler avant et après un transfert de NPM.
type Site struct {
	Name string `json:"name"`
	Path string `json:"path"`
	TLS  bool   `json:"tls"`
}

// Turn remplace une cible de NPM par une autre, partout où elle est écrite.
type Turn struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	To     string `json:"to"`
	ToPort int    `json:"toPort"`
}

var domainName = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$`)

func (o *DomainOrder) Check() error {
	for i, n := range o.Names {
		n = strings.ToLower(strings.TrimSpace(n))
		if len(n) > 253 || !domainName.MatchString(n) {
			return Refusal("« " + o.Names[i] + " » n'est pas un nom de domaine. Exemple : app.exemple.fr")
		}
		if o.Certificate == NewCertificate && strings.HasPrefix(n, "*.") {
			return Refusal("Un certificat pour « " + n + " » demande un accès à votre fournisseur de DNS. Créez-le dans NPM, puis choisissez-le ici.")
		}
		o.Names[i] = n
	}
	slices.Sort(o.Names)
	o.Names = slices.Compact(o.Names)
	switch {
	case len(o.Names) == 0:
		return Refusal("Indiquez au moins un domaine.")
	case o.Port < 1 || o.Port > 65535:
		return Refusal("Le port est un nombre entre 1 et 65535.")
	case o.Scheme != "http" && o.Scheme != "https":
		return Refusal("Choisissez http ou https.")
	case o.Certificate < NewCertificate || o.List < 0:
		return Refusal("Ce certificat ou cette liste d'accès n'existe pas.")
	}
	return nil
}

// HostFor trouve un nom sous lequel un service en joint un autre. Le nom complet
// est préféré : il ne désigne jamais deux services à la fois.
func HostFor(from, to string, full string, sources []LinkSource) string {
	i := slices.IndexFunc(sources, func(s LinkSource) bool { return s.ID == from })
	j := slices.IndexFunc(sources, func(s LinkSource) bool { return s.ID == to })
	if i < 0 || j < 0 {
		return ""
	}
	names := []string{}
	for network := range sources[i].Names {
		names = append(names, sources[j].Names[network]...)
	}
	slices.Sort(names)
	if slices.Contains(names, full) {
		names = append([]string{full}, names...)
	}
	for _, n := range names {
		if resolve(sources[i], n, sources) == to && !ambiguous(sources[i], n, to, sources) {
			return n
		}
	}
	return ""
}

func ambiguous(from LinkSource, host, to string, sources []LinkSource) bool {
	return resolve(from, host, slices.DeleteFunc(slices.Clone(sources), func(s LinkSource) bool { return s.ID == to })) != ""
}

// TargetOf reconnaît le service qu'un domaine désigne.
func TargetOf(from, host string, sources []LinkSource) string {
	i := slices.IndexFunc(sources, func(s LinkSource) bool { return s.ID == from })
	if i < 0 {
		return ""
	}
	if to := resolve(sources[i], host, sources); to != "" {
		return to
	}
	return unreachable(sources[i], host, sources)
}
