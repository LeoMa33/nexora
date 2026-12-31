package probe

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
)

var methods = []string{"GET ", "POST ", "PUT ", "HEAD ", "DELETE ", "PATCH ", "OPTIONS "}

func isRequest(b []byte) bool {
	for _, m := range methods {
		if len(b) > len(m) && string(b[:len(m)]) == m {
			return true
		}
	}
	return false
}

// header lit les en-têtes utiles d'un message HTTP/1, même coupé.
func header(b []byte, each func(name, value string)) (first string, size int, whole bool) {
	head, _, whole := bytes.Cut(b, []byte("\r\n\r\n"))
	size = len(head) + 4
	line, rest, more := strings.Cut(string(head), "\r\n")
	for more {
		var h string
		h, rest, more = strings.Cut(rest, "\r\n")
		if !more && !whole {
			break // en-tête coupé en route : sa valeur serait fausse
		}
		if name, value, ok := strings.Cut(h, ":"); ok {
			each(strings.ToLower(name), strings.TrimSpace(value))
		}
	}
	return line, size, whole
}

type asked struct {
	method, path, host, trace string
	public                    bool // relayée pour un visiteur
	check                     bool // simple contrôle de santé de Kubernetes
}

func readRequest(b []byte) (a asked, ok bool) {
	line, _, _ := header(b, func(name, value string) {
		switch name {
		case "host":
			a.host = strings.ToLower(clip(value, 200))
		case "user-agent":
			a.check = strings.HasPrefix(value, "kube-probe/")
		case "traceparent":
			if f := strings.Split(value, "-"); len(f) >= 3 && len(f[1]) == 32 {
				a.trace = f[1]
			}
		case "x-forwarded-for", "x-real-ip", "forwarded", "x-forwarded-proto":
			a.public = true
		}
	})
	f := strings.Fields(line)
	if len(f) < 2 || (len(f) >= 3 && !strings.HasPrefix(f[2], "HTTP/1")) {
		return a, false
	}
	a.method, a.path = f[0], tidyPath(f[1])
	return a, true
}

type answered struct {
	code    int
	body    int // octets à venir après les en-têtes, -1 si inconnu
	head    int // octets des en-têtes, 0 si inconnu
	endless bool
}

func readResponse(b []byte) (r answered, ok bool) {
	if !bytes.HasPrefix(b, []byte("HTTP/1.")) {
		return r, false
	}
	r.body = -1
	line, size, whole := header(b, func(name, value string) {
		switch name {
		case "content-length":
			if n, err := strconv.Atoi(value); err == nil && n >= 0 {
				r.body = n
			}
		case "content-type":
			r.endless = r.endless || strings.HasPrefix(value, "text/event-stream")
		}
	})
	f := strings.Fields(line)
	if len(f) < 2 {
		return r, false
	}
	code, err := strconv.Atoi(f[1])
	if err != nil || code < 100 || code > 599 {
		return r, false
	}
	if whole {
		r.head = size
	}
	if r.code = code; code == 204 || code == 304 {
		r.body = 0
	}
	r.endless = r.endless || code == 101
	return r, true
}

// Un long morceau d'adresse est souvent un jeton : lien de réinitialisation,
// invitation, partage.
var secretish = regexp.MustCompile(`^[A-Za-z0-9_\-.~=+%]{24,}$`)

// tidyPath retire d'une adresse tout ce qui peut être une valeur privée.
func tidyPath(p string) string {
	if i := strings.Index(p, "://"); i >= 0 { // demande faite à un proxy
		if j := strings.IndexByte(p[i+3:], '/'); j >= 0 {
			p = p[i+3+j:]
		} else {
			p = "/"
		}
	}
	p, _, _ = strings.Cut(p, "?")
	p, _, _ = strings.Cut(p, "#")
	parts := strings.Split(p, "/")
	for i, s := range parts {
		if secretish.MatchString(s) && strings.ContainsAny(s, "0123456789") && !named(s) {
			parts[i] = "…"
		}
	}
	return clip(strings.Join(parts, "/"), 200)
}

// named reconnaît un fichier, comme « app.3f2a91bc.min.js ».
func named(s string) bool {
	i := strings.LastIndexByte(s, '.')
	return i > 0 && len(s)-i <= 6 && !strings.ContainsAny(s[i+1:], "0123456789_-=%")
}

func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// helloName lit le nom demandé au début d'une connexion chiffrée.
func helloName(b []byte) string {
	if len(b) < 45 || b[0] != 22 || b[1] != 3 || b[5] != 1 {
		return ""
	}
	at := 43
	skip := func(size int) bool { // saute un champ précédé de sa longueur
		if len(b) < at+size {
			return false
		}
		n := 0
		for _, x := range b[at : at+size] {
			n = n<<8 | int(x)
		}
		at += size + n
		return at <= len(b)
	}
	if !skip(1) || !skip(2) || !skip(1) {
		return ""
	}
	at += 2
	for len(b) >= at+4 {
		kind, n := int(b[at])<<8|int(b[at+1]), int(b[at+2])<<8|int(b[at+3])
		at += 4
		if kind == 0 {
			if len(b) < at+5 {
				return ""
			}
			size := int(b[at+3])<<8 | int(b[at+4])
			if len(b) < at+5+size {
				return ""
			}
			return strings.ToLower(clip(string(b[at+5:at+5+size]), 200))
		}
		at += n
	}
	return ""
}
