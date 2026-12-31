package core

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// LinkSource est ce qu'il faut savoir d'un service pour déduire ses liens.
// Env contient les valeurs complètes : il ne sort jamais de l'agent.
//
// Names donne, pour chaque réseau, les noms sous lesquels le service y répond.
// Un alias posé sur un réseau n'existe pas sur les autres.
type LinkSource struct {
	ID    string              `json:"id"`
	Stack string              `json:"stack"`
	Names map[string][]string `json:"names"`
	// Known réunit tous ses noms, même ceux qu'aucun réseau ne permet de joindre.
	Known []string `json:"known"`
	Env   []string `json:"-"`
}

var hostKey = regexp.MustCompile(`(?i)(host|hostname|url|uri|addr|address|server|servers|endpoint|dsn|broker|brokers|upstream|backend|link|connection_?string|redis)$`)

type hostPort struct {
	host   string
	port   int
	scheme string
}

// InferLinks déduit les liens entre services à partir des adresses écrites
// dans leurs variables. Un lien n'existe que si l'appelant peut joindre ce nom :
// les deux services doivent partager le réseau où il est connu. Les appels
// configurés mais impossibles sont rendus à part.
func InferLinks(sources []LinkSource) (links, missed []Link) {
	links, missed = []Link{}, []Link{}
	seen := map[[2]string]bool{}
	for _, from := range sources {
		for _, entry := range from.Env {
			key, value, _ := strings.Cut(entry, "=")
			for _, target := range hostsIn(key, value) {
				to, list := resolve(from, target.host, sources), &links
				if to == "" && !strings.EqualFold(key, "hostname") {
					to, list = unreachable(from, target.host, sources), &missed
				}
				if to == "" || to == from.ID || seen[[2]string{from.ID, to}] {
					continue
				}
				seen[[2]string{from.ID, to}] = true
				*list = append(*list, Link{From: from.ID, To: to, Port: target.port, Via: key, Host: target.host, Entries: []string{}})
			}
		}
	}
	SortLinks(links)
	SortLinks(missed)
	return links, missed
}

// AddRoutes ajoute les redirections d'un reverse proxy aux liens connus.
func AddRoutes(links, missed []Link, routes []Route, sources []LinkSource, services []Service) ([]Link, []Link) {
	links, missed = slices.Clone(links), slices.Clone(missed)
	for _, r := range routes {
		i := slices.IndexFunc(sources, func(s LinkSource) bool { return s.ID == r.From })
		if i < 0 {
			continue
		}
		list, to := &links, ""
		if r.OnHost {
			to = publisher(services, r)
		} else if to = resolve(sources[i], r.Host, sources); to == "" {
			list, to = &missed, unreachable(sources[i], r.Host, sources)
		}
		if to == "" || to == r.From {
			continue
		}
		at := slices.IndexFunc(*list, func(l Link) bool { return l.From == r.From && l.To == to })
		if at < 0 {
			at = len(*list)
			*list = append(*list, Link{From: r.From, To: to, Port: r.Port, Host: r.Host})
		}
		// Une nouvelle liste : celle d'origine appartient au rapport de l'agent.
		l := &(*list)[at]
		entries := append(append([]string{}, l.Entries...), r.Entries...)
		slices.Sort(entries)
		l.Entries = slices.Compact(entries)
	}
	return links, missed
}

// publisher trouve le service qui ouvre un port sur le serveur.
func publisher(services []Service, r Route) string {
	for _, s := range services {
		for _, p := range s.Ports {
			if p.Published == r.Port && p.Protocol == "tcp" && (!p.Local || r.Loopback) {
				return s.ID
			}
		}
	}
	return ""
}

func SortLinks(links []Link) {
	slices.SortFunc(links, func(a, b Link) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
}

// unreachable trouve le service que l'appelant désigne sans pouvoir le joindre.
// Un nom porté par plusieurs services n'est retenu que dans la même stack.
func unreachable(from LinkSource, host string, sources []LinkSource) string {
	host = strings.TrimPrefix(strings.ToLower(host), "tasks.")
	var near, all []string
	for _, s := range sources {
		if !slices.ContainsFunc(s.Known, func(n string) bool { return strings.ToLower(n) == host }) {
			continue
		}
		if s.ID == from.ID {
			return ""
		}
		all = append(all, s.ID)
		if s.Stack != "" && s.Stack == from.Stack {
			near = append(near, s.ID)
		}
	}
	switch {
	case len(near) == 1:
		return near[0]
	case len(all) == 1:
		return all[0]
	}
	return ""
}

func resolve(from LinkSource, host string, sources []LinkSource) string {
	host = strings.TrimPrefix(strings.ToLower(host), "tasks.")
	for _, s := range sources {
		for network := range from.Names {
			if slices.ContainsFunc(s.Names[network], func(n string) bool { return strings.ToLower(n) == host }) {
				return s.ID
			}
		}
	}
	return ""
}

// hostsIn extrait les noms d'hôtes d'une valeur. Un mot seul ne compte que si
// le nom de la variable annonce une adresse : POSTGRES_USER=nextcloud n'est
// pas un lien vers le service nextcloud.
func hostsIn(key, value string) []hostPort {
	var out []hostPort
	named := hostKey.MatchString(key)
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		rest, isURL, scheme := part, false, ""
		if i := strings.Index(part, "://"); i >= 0 {
			rest, isURL, scheme = part[i+3:], true, strings.ToLower(part[:i])
		} else if i := strings.LastIndex(part, "="); i >= 0 {
			// Chaîne de connexion : Host=base;Port=5432
			if !hostKey.MatchString(part[:i]) {
				continue
			}
			rest, isURL = part[i+1:], true
		}
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			rest = rest[:i]
		}
		if i := strings.LastIndex(rest, "@"); i >= 0 {
			rest, isURL = rest[i+1:], true
		}
		host, portText, hasPort := strings.Cut(rest, ":")
		// Forme MySQL de Go : tcp(hote:3306)
		if i := strings.LastIndex(host, "("); i >= 0 {
			host, isURL = host[i+1:], true
		}
		port, err := strconv.Atoi(strings.TrimRight(portText, ")"))
		if hasPort && err != nil {
			continue
		}
		if host != "" && (isURL || hasPort || named) {
			out = append(out, hostPort{host, port, scheme})
		}
	}
	return out
}
