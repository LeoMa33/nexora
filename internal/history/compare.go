package history

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
)

const (
	kindState  = "state"  // panne et retour
	kindCrash  = "crash"  // un conteneur s'est arrêté
	kindUpdate = "update" // nouvelle image, nombre de répliques, réglages
	kindLife   = "life"   // création et suppression
	kindServer = "server"

	quiet = 2 * time.Minute // ce qui suit un changement en fait partie
	gone  = 2 * time.Minute // un service absent moins longtemps n'est pas supprimé
)

type found struct {
	at                              time.Time
	subject, name, kind, tone, text string
	count                           int
}

// memory est ce que Nexora savait au passage précédent.
type memory struct {
	Services map[string]past `json:"services"`
	Nodes    map[string]node `json:"nodes"`
	Blind    time.Time       `json:"blind"` // depuis quand Docker ne se lit plus
}

type past struct {
	Name    string            `json:"name"`
	State   core.ServiceState `json:"state"`
	Since   time.Time         `json:"since"` // début de la panne
	Fell    bool              `json:"fell"`  // panne complète déjà annoncée
	Image   string            `json:"image"`
	Digest  string            `json:"digest"`
	Desired int               `json:"desired"`
	Undone  bool              `json:"undone"`
	Updated time.Time         `json:"updated"`
	Changed time.Time         `json:"changed"` // dernier changement noté
	Crash   time.Time         `json:"crash"`   // dernier arrêt noté
	Missing time.Time         `json:"missing"`
}

type node struct {
	Name   string `json:"name"`
	Ready  bool   `json:"ready"`
	Engine string `json:"engine"`
}

func troubled(s core.ServiceState) bool { return s == core.StateDown || s == core.StateDegraded }

// settled exclut les états de passage, qui ne disent rien de durable.
func settled(s core.ServiceState) bool { return s != core.StateUpdating && s != core.StateStarting }

func (m *memory) compare(v state.View, now time.Time) []found {
	out := []found{}
	docker := func(tone, text string) {
		out = append(out, found{at: now, subject: "serveur/", name: "Docker", kind: kindServer, tone: tone, text: text})
	}
	if !v.Online {
		if m.Blind.IsZero() {
			m.Blind = now
		}
		return out
	}
	if !m.Blind.IsZero() {
		if d := now.Sub(m.Blind); d >= time.Minute {
			docker("warn", "Docker n'a pas répondu à Nexora pendant "+length(d))
		}
		m.Blind = time.Time{}
	}
	first := m.Services == nil
	if first {
		m.Services, m.Nodes = map[string]past{}, map[string]node{}
	}
	for _, n := range v.Nodes {
		was, known := m.Nodes[n.ID]
		say := func(tone, text string) {
			out = append(out, found{at: now, subject: NodeSubject(n.ID), name: n.Name, kind: kindServer, tone: tone, text: text})
		}
		switch {
		case !known && !first:
			say("good", "Serveur ajouté")
		case known && was.Ready && !n.Ready:
			say("bad", "Ne répond plus")
		case known && !was.Ready && n.Ready:
			say("good", "Répond de nouveau")
		}
		if known && was.Engine != n.Engine && n.Engine != "" && was.Engine != "" {
			say("good", "Docker est passé de "+was.Engine+" à "+n.Engine)
		}
		m.Nodes[n.ID] = node{n.Name, n.Ready, n.Engine}
	}
	for _, id := range slices.Sorted(maps.Keys(m.Nodes)) {
		if !slices.ContainsFunc(v.Nodes, func(n core.Node) bool { return n.ID == id }) {
			out = append(out, found{at: now, subject: NodeSubject(id), name: m.Nodes[id].Name, kind: kindServer, tone: "warn", text: "Serveur retiré"})
			delete(m.Nodes, id)
		}
	}

	here := map[string]bool{}
	for _, s := range v.Services {
		if strings.HasPrefix(s.Name, "nexora_local_") {
			continue // un simple passage, que Nexora recrée quand il faut
		}
		key := ServiceSubject(s)
		here[key] = true
		was, known := m.Services[key]
		next, list := step(was, known, s, now)
		if !known && first {
			list = nil
		}
		for _, e := range list {
			e.subject, e.name = key, s.Name
			out = append(out, e)
		}
		m.Services[key] = next
	}
	for _, key := range slices.Sorted(maps.Keys(m.Services)) {
		if here[key] {
			continue
		}
		p := m.Services[key]
		if p.Missing.IsZero() {
			p.Missing = now
			m.Services[key] = p
		}
		if now.Sub(p.Missing) >= gone {
			out = append(out, found{at: p.Missing, subject: key, name: p.Name, kind: kindLife, tone: "idle", text: "Supprimé"})
			delete(m.Services, key)
		}
	}
	return out
}

// step compare un service à ce qui en était connu.
func step(was past, known bool, s core.Service, now time.Time) (past, []found) {
	next := past{Name: s.Name, State: s.State, Since: was.Since, Fell: was.Fell, Image: s.Image, Digest: s.Digest, Desired: s.Desired, Undone: s.Undone, Updated: s.UpdatedAt, Changed: was.Changed, Crash: was.Crash}
	out := []found{}
	add := func(at time.Time, kind, tone, text string) {
		out = append(out, found{at: at, kind: kind, tone: tone, text: text, count: 1})
	}

	// Les arrêts, dans l'ordre où ils ont eu lieu.
	crashes, reason, last := 0, "", was.Crash
	if !known {
		last = s.CreatedAt
	}
	next.Crash = last
	for _, t := range s.Tasks {
		if (t.State != "failed" && t.State != "rejected") || !t.Since.After(last) {
			continue
		}
		crashes++
		if t.Since.After(next.Crash) {
			next.Crash, reason = t.Since, t.Error
		}
	}
	if !known {
		add(now, kindLife, "idle", "Créé avec l'image "+s.Image)
	}
	if crashes > 0 {
		out = append(out, found{at: next.Crash, kind: kindCrash, tone: "warn", text: Explain(reason), count: crashes})
	}
	if !known {
		if troubled(s.State) {
			next.Since, next.Fell = now, s.State == core.StateDown
		}
		return next, out
	}

	changed := false
	switch {
	case s.Undone && !was.Undone:
		add(now, kindUpdate, "warn", "Mise à jour annulée. "+Explain(s.Issue))
		changed = true
	case s.Image != was.Image:
		add(now, kindUpdate, "good", "Passe de "+was.Image+" à "+s.Image)
		changed = true
	case s.Digest != was.Digest && s.Digest != "" && was.Digest != "":
		add(now, kindUpdate, "good", "Nouvelle version de l'image "+s.Image)
		changed = true
	}
	job := strings.HasSuffix(s.Mode, "-job")
	if s.Mode == "replicated" && s.Desired != was.Desired && s.Desired > 0 && was.Desired > 0 {
		add(now, kindUpdate, "idle", fmt.Sprintf("%s au lieu de %d", replicas(s.Desired), was.Desired))
		changed = true
	}
	stopped := (s.State == core.StateStopped) != (was.State == core.StateStopped)
	// Swarm change aussi cette date quand une mise à jour se termine.
	if s.Orchestrator == core.KindSwarm && !job && !changed && !stopped && s.UpdatedAt.After(was.Updated) && now.Sub(was.Changed) > quiet {
		if settled(s.State) {
			add(now, kindUpdate, "idle", "Relancé, ou réglages changés")
			changed = true
		} else {
			next.Updated = was.Updated // l'annoncer une fois le service prêt
		}
	}
	if changed || stopped {
		next.Changed = now
	}

	if !settled(s.State) {
		// Garder le dernier état durable : c'est lui qu'il faudra comparer.
		next.State = was.State
		return next, out
	}
	why := ""
	if crashes == 0 { // sinon l'arrêt noté juste avant le dit déjà
		why = ". " + Explain(s.Issue)
	}
	switch {
	case s.State == core.StateStopped && was.State != core.StateStopped:
		add(now, kindState, "idle", "Arrêté")
	case s.State == core.StateDown && !was.Fell:
		add(now, kindState, "bad", "En panne"+why)
		next.Fell = true
	case s.State == core.StateDegraded && !troubled(was.State):
		add(now, kindState, "warn", "Fonctionne mal"+why)
	case s.State == core.StateOK && troubled(was.State):
		text := "Fonctionne de nouveau"
		if !was.Since.IsZero() {
			text += ", après " + length(now.Sub(was.Since))
		}
		add(now, kindState, "good", text)
	case s.State == core.StateOK && was.State == core.StateStopped:
		add(now, kindState, "good", "Démarré")
	}
	if !troubled(s.State) {
		next.Since, next.Fell = time.Time{}, false
	} else if !troubled(was.State) {
		next.Since = now
	}
	return next, out
}

func replicas(n int) string {
	if n > 1 {
		return fmt.Sprintf("%d répliques", n)
	}
	return "1 réplique"
}

var exit = regexp.MustCompile(`(?:non-zero exit|exited with code|exit code)\D*(\d+)`)

// Explain dit en clair pourquoi un conteneur s'est arrêté.
func Explain(reason string) string {
	m := exit.FindStringSubmatch(reason)
	if m == nil {
		return cmp.Or(strings.TrimSpace(reason), "Son conteneur s'est arrêté sans donner de raison")
	}
	if strings.Contains(reason, "unhealthy") {
		return "Arrêté parce que son contrôle de santé échouait"
	}
	switch m[1] {
	case "137":
		return "Arrêté de force (code 137), souvent faute de mémoire"
	case "139":
		return "Son programme a planté (code 139)"
	case "143":
		return "Arrêté à la demande du système (code 143)"
	case "126", "127":
		return "Sa commande de démarrage est introuvable ou interdite (code " + m[1] + ")"
	}
	return "Son programme s'est arrêté en erreur (code " + m[1] + ")"
}

func length(d time.Duration) string {
	switch m := int(d.Round(time.Minute).Minutes()); {
	case m < 1:
		return "moins d'une minute"
	case m == 1:
		return "une minute"
	case m < 120:
		return fmt.Sprintf("%d minutes", m)
	case m < 48*60:
		return fmt.Sprintf("%d heures", m/60)
	default:
		return fmt.Sprintf("%d jours", m/60/24)
	}
}
