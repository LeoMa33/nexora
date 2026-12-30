package npm

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

// readFiles rend les fichiers où une cible est écrite en toutes lettres.
const readFiles = ask + `
const fs = require('node:fs')
function answer(q, done) {
  const out = {}
  for (const dir of ['proxy_host', 'redirection_host', 'dead_host', 'stream', 'custom'].map((d) => '/data/nginx/' + d))
    if (fs.existsSync(dir))
      for (const f of fs.readdirSync(dir)) if (f.endsWith('.conf')) out[dir + '/' + f] = fs.readFileSync(dir + '/' + f, 'utf8')
  done(out)
}
`

const writeFiles = ask + `
const fs = require('node:fs')
function answer(q, done) {
  for (const [f, text] of Object.entries(q)) fs.writeFileSync(f, text)
  done(Object.keys(q).length)
}
`

// probe demande chaque page à NPM comme le ferait un visiteur. Zéro veut dire
// sans réponse.
const probe = ask + `
function answer(sites, done) {
  const out = sites.map(() => 0)
  let next = 0, left = sites.length
  if (!left) return done(out)
  const one = () => {
    const i = next++
    if (i >= sites.length) return
    const s = sites[i]
    let over = false
    const end = (code) => {
      if (over) return
      over = true
      out[i] = code
      if (--left === 0) return done(out)
      one()
    }
    const req = require(s.tls ? 'node:https' : 'node:http').request(
      { host: '127.0.0.1', port: s.tls ? 443 : 80, path: s.path || '/', servername: s.name, headers: { host: s.name }, rejectUnauthorized: false, agent: false, timeout: 8000 },
      (r) => { r.resume(); end(r.statusCode) },
    )
    req.on('timeout', () => req.destroy(new Error('trop long'))).on('error', () => end(0)).end()
  }
  for (let i = 0; i < 8; i++) one()
}
`

// Probe rend le code HTTP de chaque site, dans l'ordre reçu.
func (a API) Probe(ctx context.Context, sites []core.Site) ([]int, error) {
	out := []int{}
	return out, a.run(ctx, probe, sites, &out)
}

// written reconnaît une cible écrite à la main dans un réglage de nginx.
var written = regexp.MustCompile(`(?m)((?:proxy_pass|grpc_pass)\s+(?:(https?|grpcs?)://)?|^\s*server\s+)([A-Za-z0-9_][A-Za-z0-9_.-]*)(?::(\d+))?([/;\s?$])`)

// targets lit les cibles d'un texte. Sans port, nginx prend celui du protocole.
func targets(text string, each func(host string, port int) string) string {
	return written.ReplaceAllStringFunc(text, func(all string) string {
		m := written.FindStringSubmatch(all)
		port, _ := strconv.Atoi(m[4])
		if port == 0 {
			if port = 80; m[2] == "https" || m[2] == "grpcs" {
				port = 443
			}
		}
		if next := each(m[3], port); next != "" {
			return m[1] + next + m[5]
		}
		return all
	})
}

func hidden(at, text string) []core.DomainPath {
	out := []core.DomainPath{}
	targets(text, func(host string, port int) string {
		out = append(out, core.DomainPath{Path: at, Host: host, Port: port, Written: true})
		return ""
	})
	return out
}

type turns []core.Turn

func (t turns) find(host string, port int) (core.Turn, bool) {
	i := slices.IndexFunc(t, func(x core.Turn) bool { return strings.EqualFold(x.Host, host) && x.Port == port })
	if i < 0 {
		return core.Turn{}, false
	}
	return t[i], true
}

func (t turns) rewrite(text string) string {
	return targets(text, func(host string, port int) string {
		if x, ok := t.find(host, port); ok {
			return x.To + ":" + strconv.Itoa(x.ToPort)
		}
		return ""
	})
}

// swap change une cible rangée en deux champs. Un chemin peut suivre le nom.
func (t turns) swap(in, change map[string]any, host, port string) {
	name, _ := in[host].(string)
	number, _ := in[port].(float64)
	at, path, cut := strings.Cut(name, "/")
	x, ok := t.find(at, int(number))
	if !ok {
		return
	}
	if name = x.To; cut {
		name += "/" + path
	}
	change[host], change[port] = name, x.ToPort
}

// Retarget remplace des cibles partout dans NPM : d'abord dans ses fichiers, car
// nginx refuse de démarrer sur un nom inconnu, puis dans sa base.
func (a API) Retarget(ctx context.Context, list []core.Turn) error {
	t := turns(list)
	files, changed := map[string]string{}, map[string]string{}
	if err := a.run(ctx, readFiles, nil, &files); err != nil {
		return err
	}
	for name, text := range files {
		if next := t.rewrite(text); next != text {
			changed[name] = next
		}
	}
	if len(changed) > 0 {
		var n int
		if err := a.run(ctx, writeFiles, changed, &n); err != nil {
			return err
		}
	}
	for _, kind := range []string{"proxy-hosts", "redirection-hosts", "dead-hosts", "streams"} {
		hosts, err := do[[]map[string]any](ctx, a, "GET", "/nginx/"+kind, nil)
		if err != nil {
			return err
		}
		for _, h := range hosts {
			change := map[string]any{}
			t.swap(h, change, "forward_host", "forward_port")
			t.swap(h, change, "forwarding_host", "forwarding_port")
			t.text(h, change)
			if places, _ := h["locations"].([]any); len(places) > 0 {
				moved := false
				for i, p := range places {
					place, _ := p.(map[string]any)
					part := map[string]any{}
					t.swap(place, part, "forward_host", "forward_port")
					t.text(place, part)
					if len(part) > 0 {
						next := maps.Clone(place)
						maps.Copy(next, part)
						places[i], moved = next, true
					}
				}
				if moved {
					change["locations"] = places
				}
			}
			id, _ := h["id"].(float64)
			if len(change) == 0 || id == 0 {
				continue
			}
			if _, err := do[json.RawMessage](ctx, a, "PUT", "/nginx/"+kind+"/"+strconv.Itoa(int(id)), change); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t turns) text(in, change map[string]any) {
	if old, _ := in["advanced_config"].(string); old != "" {
		if next := t.rewrite(old); next != old {
			change["advanced_config"] = next
		}
	}
}
