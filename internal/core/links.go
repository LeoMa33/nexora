package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// LinkSource est ce qu'il faut savoir d'un service pour déduire ses liens.
// Env contient les valeurs complètes : cette structure ne sort pas de l'agent.
type LinkSource struct {
	ID       string
	Names    []string
	Networks []string
	Env      []string
}

var hostKey = regexp.MustCompile(`(?i)(host|hostname|url|uri|addr|address|server|servers|endpoint|dsn|broker|brokers|upstream|backend|link|connection_?string|redis)$`)

type hostPort struct {
	host string
	port int
}

// InferLinks déduit les liens entre services à partir des adresses écrites
// dans leurs variables. Deux services doivent partager un réseau.
func InferLinks(sources []LinkSource) []Link {
	links := []Link{}
	seen := map[[2]string]bool{}
	for _, from := range sources {
		for _, entry := range from.Env {
			key, value, _ := strings.Cut(entry, "=")
			for _, target := range hostsIn(key, value) {
				to := resolve(from, target.host, sources)
				if to == "" || to == from.ID || seen[[2]string{from.ID, to}] {
					continue
				}
				seen[[2]string{from.ID, to}] = true
				links = append(links, Link{From: from.ID, To: to, Port: target.port, Via: key})
			}
		}
	}
	sort.Slice(links, func(i, j int) bool {
		if links[i].From != links[j].From {
			return links[i].From < links[j].From
		}
		return links[i].To < links[j].To
	})
	return links
}

func resolve(from LinkSource, host string, sources []LinkSource) string {
	host = strings.TrimPrefix(strings.ToLower(host), "tasks.")
	for _, s := range sources {
		if !shareNetwork(from.Networks, s.Networks) {
			continue
		}
		for _, n := range s.Names {
			if strings.ToLower(n) == host {
				return s.ID
			}
		}
	}
	return ""
}

func shareNetwork(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// hostsIn extrait les noms d'hôtes d'une valeur. Un mot seul ne compte que si
// le nom de la variable annonce une adresse : POSTGRES_USER=nextcloud n'est
// pas un lien vers le service nextcloud.
func hostsIn(key, value string) []hostPort {
	var out []hostPort
	named := hostKey.MatchString(key)
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		rest, isURL := part, false
		if i := strings.Index(part, "://"); i >= 0 {
			rest, isURL = part[i+3:], true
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
			out = append(out, hostPort{host, port})
		}
	}
	return out
}
