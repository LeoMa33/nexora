package core

import (
	"context"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// KubeNet est le chemin entre Docker et Kubernetes sur un même serveur. Ce
// n'est pas un réseau à créer : le serveur transmet déjà ce qu'un conteneur
// envoie à l'adresse fixe d'un service Kubernetes.
const KubeNet = "serveur"

// passageMark précède, dans les liens lus par l'agent, le nom d'un passage dont
// seul le serveur de Nexora connaît la cible.
const passageMark = "passage:"

func PassageLink(id string) string { return passageMark + id }

// PassageOf rend le passage qu'un lien désigne.
func PassageOf(link string) (id string, ok bool) { return strings.CutPrefix(link, passageMark) }

// KubeHost est le nom complet d'un service du cluster, écrit « nom.espace ».
// nginx ne connaît pas les noms courts de Kubernetes.
func KubeHost(place string) string { return place + ".svc.cluster.local" }

// KubeDoor est l'adresse fixe d'un service Kubernetes. Elle n'est pas ouverte à
// Internet et ne change ni au redémarrage du serveur, ni à celui de K3s.
type KubeDoor struct {
	Service string `json:"service"`
	Name    string `json:"name"` // utilisable depuis Kubernetes
	Host    string `json:"host"` // utilisable aussi depuis Docker
	Port    int    `json:"port"`
	Target  int    `json:"target"`
	// Public est vrai si le service demande ce port du serveur pour Internet.
	Public bool `json:"public"`
}

// DoorOrder donne une adresse fixe à un service Kubernetes qui n'en a pas.
type DoorOrder struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
}

// Passage donne à un service de Swarm ou de Compose un nom dans Kubernetes.
type Passage struct {
	ID    string `json:"id"` // espace/nom
	Space string `json:"space"`
	Name  string `json:"name"`
	// From est le service Kubernetes pour lequel il a été ouvert.
	From string `json:"from"`
	// To est vide quand la cible a disparu.
	To      string `json:"to"`
	Service string `json:"service"` // nom complet de la cible
	Compose bool   `json:"compose"`
	Target  int    `json:"target"`
	Port    int    `json:"port"` // du relais, sur le serveur
	State   string `json:"state" enum:"ok,starting,failed"`
	Problem string `json:"problem"`
}

// PassageOrder ouvre un passage, de Kubernetes vers Docker.
type PassageOrder struct {
	From   string `json:"from" pattern:"^[a-z0-9]{10,64}$"`
	To     string `json:"to" pattern:"^[a-z0-9]{10,64}$"`
	Target int    `json:"target" minimum:"1" maximum:"65535"`
	Name   string `json:"name" maxLength:"63"`
}

var kubeName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (o PassageOrder) Check() error {
	if !kubeName.MatchString(o.Name) {
		return Refusal("Le nom ne peut contenir que des minuscules, des chiffres et des tirets, et commence par une lettre.")
	}
	return nil
}

// RelayOrder ouvre à Kubernetes un service de Docker.
type RelayOrder struct {
	Service string `json:"service"`
	Target  int    `json:"target"`
}

// Relay est un port du serveur que seuls ses conteneurs et ses pods atteignent.
type Relay struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Service string `json:"service"`
	Compose bool   `json:"compose"`
	Fresh   bool   `json:"fresh"` // il n'existait pas encore
}

type PassageSpec struct {
	Order PassageOrder `json:"order"`
	Relay Relay        `json:"relay"`
}

// Bridger relie les services de Docker et ceux de Kubernetes.
type Bridger interface {
	OpenRelay(ctx context.Context, o RelayOrder) (Relay, error)
	AddDoor(ctx context.Context, o DoorOrder) (KubeDoor, error)
	AddPassage(ctx context.Context, p PassageSpec) error
	DropPassage(ctx context.Context, id string) error
}

// AddressCalls liste les adresses privées que des services appellent
// directement. L'une d'elles peut être celle d'un service Kubernetes.
func AddressCalls(sources []LinkSource) []Link {
	out := []Link{}
	for _, from := range sources {
		for _, entry := range from.Env {
			key, value, _ := strings.Cut(entry, "=")
			for _, t := range hostsIn(key, value) {
				if a, err := netip.ParseAddr(t.host); err != nil || !a.IsPrivate() || resolve(from, t.host, sources) != "" {
					continue
				}
				out = append(out, Link{From: from.ID, Port: t.port, Via: key, Host: t.host, Entries: []string{}})
			}
		}
	}
	return out
}

// Bridge ajoute à l'annuaire les adresses de Kubernetes, et aux liens les
// appels qui passent d'un orchestrateur à l'autre. near liste les services de
// Docker qui peuvent joindre ces adresses.
func Bridge(directory []LinkSource, calls []Link, k Kube, passages []Passage, near map[string]bool) (dir []LinkSource, links, missed []Link) {
	dir, links, missed = slices.Clone(directory), []Link{}, []Link{}
	for i, s := range dir {
		if near[s.ID] {
			names := map[string][]string{KubeNet: {}}
			for network, list := range s.Names {
				names[network] = list
			}
			dir[i].Names = names
		}
	}
	at := map[string]int{}
	for _, d := range k.Doors {
		i, ok := at[d.Service]
		if !ok {
			i = len(dir)
			at[d.Service] = i
			dir = append(dir, LinkSource{ID: d.Service, Names: map[string][]string{KubeNet: {}}, Known: []string{}})
		}
		if !slices.Contains(dir[i].Known, d.Host) {
			dir[i].Known = append(dir[i].Known, d.Host)
			dir[i].Names[KubeNet] = append(dir[i].Names[KubeNet], d.Host)
		}
	}
	for _, c := range calls {
		n := slices.IndexFunc(k.Doors, func(d KubeDoor) bool { return d.Host == c.Host && (c.Port == 0 || d.Port == c.Port) })
		here := n >= 0 && near[c.From]
		if n < 0 { // la bonne adresse, mais un port qui n'y est pas ouvert
			n = slices.IndexFunc(k.Doors, func(d KubeDoor) bool { return d.Host == c.Host })
		}
		if n < 0 {
			continue
		}
		if c.To = k.Doors[n].Service; here {
			links = addLink(links, c)
		} else {
			missed = addLink(missed, c)
		}
	}
	// Les appels d'un service Kubernetes vers un passage mènent à sa cible.
	turn := func(list, out []Link) []Link {
		for _, l := range list {
			id, ok := PassageOf(l.To)
			if ok {
				i := slices.IndexFunc(passages, func(p Passage) bool { return p.ID == id })
				if i < 0 || passages[i].To == "" {
					continue
				}
				l.To = passages[i].To
			}
			out = addLink(out, l)
		}
		return out
	}
	return dir, turn(k.Links, links), turn(k.Missed, missed)
}

func addLink(list []Link, l Link) []Link {
	i := slices.IndexFunc(list, func(x Link) bool { return x.From == l.From && x.To == l.To })
	if i < 0 {
		return append(list, l)
	}
	for _, e := range l.Entries {
		if !slices.Contains(list[i].Entries, e) {
			list[i].Entries = append(slices.Clone(list[i].Entries), e)
		}
	}
	return list
}
