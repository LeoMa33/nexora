package core

import (
	"cmp"
	"context"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Outlet est une adresse d'Internet qu'un service appelle. Un port à zéro les
// désigne tous.
type Outlet struct {
	Host string `json:"host" minLength:"1" maxLength:"253"`
	Port int    `json:"port" minimum:"0" maximum:"65535"`
}

func (o Outlet) String() string {
	if o.Port == 0 {
		return o.Host
	}
	return o.Host + ":" + strconv.Itoa(o.Port)
}

// Internet dit si un service peut appeler Internet. Coupé, il ne joint plus que
// les adresses de Allow. Répondre à un visiteur reste toujours possible.
type Internet struct {
	Cut     bool     `json:"cut"`
	Allow   []Outlet `json:"allow"`
	Problem string   `json:"problem"`
}

// InternetOrder change ce réglage. Name et Compose désignent un service de
// Docker sur un serveur qui ne connaît pas les identifiants de Swarm.
type InternetOrder struct {
	Service string   `json:"service"`
	Name    string   `json:"name"`
	Compose bool     `json:"compose"`
	Cut     bool     `json:"cut"`
	Allow   []Outlet `json:"allow"`
}

// Cut est un service de Docker privé d'Internet sur un serveur.
type Cut struct {
	Name    string   `json:"name"`
	Compose bool     `json:"compose"`
	Allow   []Outlet `json:"allow"`
	Problem string   `json:"problem,omitempty"`
}

// Caller a le droit d'appeler un service Kubernetes. Service est son nom
// complet, ou vide pour tout ce qui vient d'en dehors du cluster : Swarm,
// Compose et les visiteurs. Sans port, il les a tous.
type Caller struct {
	Service string `json:"service" maxLength:"320"`
	Ports   []int  `json:"ports" maxItems:"30" minimum:"1" maximum:"65535"`
}

func (c Caller) String() string {
	name := cmp.Or(c.Service, "hors du cluster")
	for i, p := range c.Ports {
		if i == 0 {
			name += " (port "
		} else {
			name += ", "
		}
		name += strconv.Itoa(p)
	}
	if len(c.Ports) > 0 {
		name += ")"
	}
	return name
}

// Callers dit qui peut appeler un service Kubernetes.
type Callers struct {
	// Only est faux quand tout le monde le peut, comme Kubernetes le fait d'habitude.
	Only    bool     `json:"only"`
	List    []Caller `json:"list" maxItems:"100"`
	Problem string   `json:"problem"`
}

type CallersOrder struct {
	Service string   `json:"service"`
	Only    bool     `json:"only"`
	List    []Caller `json:"list"`
}

// NetGuard limite ce qu'un service peut joindre, et qui peut le joindre.
type NetGuard interface {
	SetInternet(ctx context.Context, o InternetOrder) error
	SetCallers(ctx context.Context, o CallersOrder) error
}

var hostName = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)+[a-z0-9-]{2,63}$`)

// CheckOutlets range les adresses et refuse celles qui ne veulent rien dire.
func CheckOutlets(list []Outlet) ([]Outlet, error) {
	out := []Outlet{}
	for _, x := range list {
		x.Host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(x.Host)), ".")
		if a, err := netip.ParseAddr(x.Host); err == nil {
			x.Host = a.Unmap().String()
		} else if !hostName.MatchString(x.Host) {
			return nil, Refusal("« " + x.Host + " » n'est pas une adresse. Écrivez-la comme « api.exemple.com », sans « https:// » ni chemin.")
		}
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out, nil
}

// FillInternet donne des listes, même vides, aux services sans réglage, et
// retire de leurs appels vos propres domaines.
func FillInternet(services []Service, links []Link, sites []KubeSpot) {
	mine := map[string]bool{}
	for _, l := range links {
		for _, e := range l.Entries {
			mine[e] = true
		}
	}
	for _, x := range sites {
		mine[x.Host] = true
	}
	for i := range services {
		if services[i].Internet.Allow == nil {
			services[i].Internet.Allow = []Outlet{}
		}
		if services[i].Calls == nil {
			services[i].Calls = []Outlet{}
		}
		services[i].Calls = slices.DeleteFunc(services[i].Calls, func(o Outlet) bool { return mine[o.Host] })
	}
}

// ours reconnaît les variables qui portent l'adresse du service lui-même.
var ours = regexp.MustCompile(`(?i)(trusted|allowed|public|external|cors|origin|domain|site|base_?ur[li]|app_?ur[li]|root_?ur[li]|server_?name|virtual_?host|redirect|callback|overwrite|hostname|fqdn)`)

var schemes = map[string]int{"http": 80, "https": 443, "ws": 80, "wss": 443, "smtp": 25, "smtps": 465, "imaps": 993, "postgres": 5432, "postgresql": 5432, "mysql": 3306, "redis": 6379, "rediss": 6379, "amqp": 5672, "amqps": 5671}

// FillCalls ajoute à chaque service les adresses d'Internet écrites dans ses
// variables.
func FillCalls(services []Service, sources []LinkSource) {
	known := map[string]bool{}
	for _, s := range sources {
		for _, n := range s.Known {
			known[strings.ToLower(n)] = true
		}
	}
	for i := range services {
		services[i].Calls = []Outlet{}
		at := slices.IndexFunc(sources, func(s LinkSource) bool { return s.ID == services[i].ID })
		if at < 0 {
			continue
		}
		for _, entry := range sources[at].Env {
			key, value, _ := strings.Cut(entry, "=")
			if ours.MatchString(key) {
				continue
			}
			for _, t := range hostsIn(key, value) {
				x := Outlet{strings.ToLower(t.host), t.port}
				if x.Port == 0 {
					x.Port = schemes[t.scheme]
				}
				if outward(x.Host) && !known[x.Host] && !slices.Contains(services[i].Calls, x) {
					services[i].Calls = append(services[i].Calls, x)
				}
			}
		}
	}
}

func outward(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.IsGlobalUnicast() && !a.IsPrivate()
	}
	last := host[strings.LastIndex(host, ".")+1:]
	return hostName.MatchString(host) && !regexp.MustCompile(`[^a-z]`).MatchString(last) &&
		!slices.Contains([]string{"local", "internal", "localhost", "lan", "home", "svc", "sock", "conf", "json", "yml", "yaml", "php", "js", "test"}, last)
}

// MissedByFilter explique un appel qu'une règle de Nexora refuse.
const MissedByFilter = "filtre"

// Filter passe parmi les appels impossibles ceux que les règles refusent.
func Filter(links, missed []Link, services []Service, doors []KubeDoor) ([]Link, []Link) {
	by := map[string]Service{}
	for _, s := range services {
		by[s.ID] = s
	}
	out := []Link{}
	missed = slices.Clone(missed)
	for _, l := range links {
		to := by[l.To]
		if to.Callers == nil || !to.Callers.Only || l.From == l.To || to.Callers.lets(by[l.From], portBehind(l, doors)) {
			out = append(out, l)
			continue
		}
		l.Why = MissedByFilter
		missed = append(missed, l)
	}
	return out, missed
}

// portBehind traduit le port d'une adresse de Kubernetes en celui du conteneur,
// le seul que les règles connaissent.
func portBehind(l Link, doors []KubeDoor) int {
	for _, d := range doors {
		if d.Service == l.To && d.Port == l.Port {
			return d.Target
		}
	}
	return l.Port
}

func (c Callers) lets(from Service, port int) bool {
	name := ""
	if from.Orchestrator == KindKubernetes {
		name = strings.TrimSuffix(from.Name, TrialSuffix)
	}
	return slices.ContainsFunc(c.List, func(x Caller) bool {
		return x.Service == name && (len(x.Ports) == 0 || port == 0 || slices.Contains(x.Ports, port))
	})
}
