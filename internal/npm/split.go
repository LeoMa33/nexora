package npm

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	splitTop = "# Nexora : partage avec la nouvelle version, à ne pas modifier"
	splitEnd = "# Nexora : fin du partage"
)

var (
	splitBlock = regexp.MustCompile(`(?s)\n*` + regexp.QuoteMeta(splitTop) + `.*?` + regexp.QuoteMeta(splitEnd) + `\n*`)
	splitShare = regexp.MustCompile(`# Part : (\d+) %`)
	hostName   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

// Un visiteur garde sa version : elle dépend de son adresse. Quand NPM ne voit
// que l'adresse d'un relais, elle dépend de sa connexion.
const splitText = splitTop + `
# Part : %d %%
set $nexora_part 0;
set $nexora_qui relais;
if ($connection ~ "%s") {
  set $nexora_part 1;
}
if ($remote_addr !~ "%s") {
  set $nexora_part 0;
  set $nexora_qui $remote_addr;
}
if ($nexora_qui ~ "%s") {
  set $nexora_part 1;
}
if ($nexora_part) {
  set $server "%s";
  set $port %d;
}
` + splitEnd

// inner reconnaît une adresse qui n'est pas celle d'un visiteur d'Internet.
const inner = `^(10\.|127\.|192\.168\.|169\.254\.|172\.(1[6-9]|2[0-9]|3[01])\.|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.|f[cd]|fe80:|::1$)`

// connections retient les connexions dont le numéro finit par moins de share.
func connections(share int) string {
	list := []string{}
	for n := range share {
		if n < 10 {
			list = append(list, "(^|0)"+strconv.Itoa(n))
		} else {
			list = append(list, strconv.Itoa(n))
		}
	}
	return "(" + strings.Join(list, "|") + ")$"
}

// addresses retient les adresses dont la fin tombe dans la part demandée.
func addresses(share int) string {
	four, six := []string{}, []string{}
	for n := range (256*share + 50) / 100 {
		four, six = append(four, strconv.Itoa(n)), append(six, fmt.Sprintf("%02x", n))
	}
	return `(\.(` + strings.Join(four, "|") + `)|:[0-9a-f]*(` + strings.Join(six, "|") + `))$`
}

// withSplit ajoute, change ou retire le partage dans les réglages d'un domaine.
func withSplit(text string, o core.SplitOrder) string {
	rest := splitBlock.ReplaceAllString(text, "\n\n")
	if strings.TrimSpace(rest) == "" {
		rest = ""
	}
	if rest != text {
		rest = strings.TrimRight(rest, "\n")
	}
	if o.Host == "" || o.Share <= 0 {
		return rest
	}
	block := fmt.Sprintf(splitText, o.Share, connections(o.Share), inner, addresses(o.Share), o.Host, o.Port)
	if rest == "" {
		return block
	}
	return rest + "\n\n" + block
}

// asideOf relit le partage écrit par Nexora.
func asideOf(text string) *core.DomainAside {
	block := splitBlock.FindString(text)
	server, port, share := serverSet.FindStringSubmatch(block), portSet.FindStringSubmatch(block), splitShare.FindStringSubmatch(block)
	if server == nil || port == nil || share == nil {
		return nil
	}
	out := core.DomainAside{Host: server[1]}
	out.Port, _ = strconv.Atoi(port[1])
	out.Share, _ = strconv.Atoi(share[1])
	return &out
}

// knock attend qu'une adresse réponde à NPM six fois de suite, quelle que soit
// la réponse : juste après son ouverture, un passage peut encore vaciller. Une connexion acceptée ne suffit pas : un relais accepte avant de
// joindre sa cible.
const knock = ask + `
function answer(q, done) {
  const web = require(q.scheme === 'https' ? 'node:https' : 'node:http')
  const end = Date.now() + 15000
  let good = 0
  const one = () => {
    let over = false
    const out = (ok) => {
      if (over) return
      over = true
      r.destroy()
      good = ok ? good + 1 : 0
      if (good === 6) return done(true)
      if (Date.now() > end) return done(false)
      setTimeout(one, 400)
    }
    const r = web.request({ host: q.host, port: q.port, method: 'HEAD', path: '/', headers: { host: q.name }, timeout: 3000, rejectUnauthorized: false, agent: false })
    r.on('response', () => out(true)).on('timeout', () => out(false)).on('error', () => out(false)).on('close', () => out(false))
    r.end()
  }
  one()
}
`

// Split partage les visiteurs d'un domaine. nginx refuse parfois un réglage :
// NPM couperait alors le domaine, donc l'ancien est remis aussitôt.
func (a API) Split(ctx context.Context, o core.SplitOrder) error {
	if o.Host != "" && (!hostName.MatchString(o.Host) || o.Port < 1 || o.Port > 65535 || o.Share < 0 || o.Share > 100) {
		return core.Refusal("Cette destination n'est pas valable.")
	}
	path := "/nginx/proxy-hosts/" + strconv.Itoa(o.ID)
	h, err := do[host](ctx, a, "GET", path, nil)
	if err != nil {
		return err
	}
	if o.Host != "" {
		for _, l := range h.Locations {
			if l.Path == "/" {
				return core.Refusal(first(h.Names) + " a une règle à part pour « / » dans NPM : ses visiteurs ne peuvent pas être partagés.")
			}
		}
	}
	if o.Host != "" && o.Share > 0 {
		// Un passage tout juste ouvert met un instant à répondre : aucun visiteur
		// ne doit arriver avant.
		var open bool
		if err := a.run(ctx, knock, map[string]any{"scheme": h.Scheme, "name": first(h.Names), "host": o.Host, "port": o.Port}, &open); err != nil {
			return err
		}
		if !open {
			return core.Refusal("La nouvelle version ne répond pas encore à NPM.")
		}
	}
	next := withSplit(h.Advanced, o)
	if next == h.Advanced {
		return nil
	}
	put := func(ctx context.Context, text string) error {
		_, err := do[json.RawMessage](ctx, a, "PUT", path, map[string]any{"advanced_config": text})
		return err
	}
	if err := put(ctx, next); err != nil {
		return err
	}
	now, err := do[host](ctx, a, "GET", path, nil)
	if err != nil {
		return err
	}
	broken := func(h host) bool { return h.Meta.Online != nil && !*h.Meta.Online }
	if !broken(now) || broken(h) {
		return nil
	}
	if err := put(context.WithoutCancel(ctx), h.Advanced); err != nil {
		return fmt.Errorf("remettre les réglages de %s : %w", first(h.Names), err)
	}
	return core.Refusal("nginx a refusé le partage de " + first(h.Names) + ", l'ancien réglage est remis. " + cmp.Or(now.Meta.Err, ""))
}

func first(names []string) string {
	if i := slices.IndexFunc(names, func(n string) bool { return n != "" }); i >= 0 {
		return names[i]
	}
	return "Ce domaine"
}
