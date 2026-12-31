package probe

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
)

// veil remplace par « ? » chaque valeur d'une requête SQL : texte, nombre et
// commentaire. quotes vaut `'"` pour MySQL, où "…" est aussi un texte.
func veil(sql, quotes string) string {
	var out strings.Builder
	space := false
	put := func(s string) {
		if space && out.Len() > 0 {
			out.WriteByte(' ')
		}
		space = false
		out.WriteString(s)
	}
	word := func(c byte) bool {
		return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; i < len(sql) && out.Len() < 400; {
		c := sql[i]
		switch {
		case c <= ' ':
			space = true
			i++
		case strings.IndexByte(quotes, c) >= 0:
			for i++; i < len(sql); i++ {
				if sql[i] == '\\' {
					i++
				} else if sql[i] == c {
					if i+1 < len(sql) && sql[i+1] == c {
						i++
						continue
					}
					break
				}
			}
			i++
			put("?")
		case strings.HasPrefix(sql[i:], "/*"):
			if end := strings.Index(sql[i:], "*/"); end < 0 {
				i = len(sql)
			} else {
				i += end + 2
			}
			space = true
		case strings.HasPrefix(sql[i:], "--"):
			if end := strings.IndexByte(sql[i:], '\n'); end < 0 {
				i = len(sql)
			} else {
				i += end
			}
			space = true
		case c == '$' && dollar.MatchString(sql[i:]):
			tag := dollar.FindString(sql[i:])
			if end := strings.Index(sql[i+len(tag):], tag); end < 0 {
				i = len(sql)
			} else {
				i += end + 2*len(tag)
			}
			put("?")
		case c == '$': // paramètre numéroté
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			put(sql[i:j])
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(sql) && (word(sql[j]) || sql[j] == '.') {
				j++
			}
			put("?")
			i = j
		case word(c):
			j := i
			for j < len(sql) && word(sql[j]) {
				j++
			}
			put(sql[i:j])
			i = j
		default:
			put(string(c))
			i++
		}
	}
	return clip(many.ReplaceAllString(out.String(), "(?, …)"), 200)
}

var (
	dollar = regexp.MustCompile(`^\$[A-Za-z_]*\$`)
	many   = regexp.MustCompile(`\(\s?\?(?:\s?,\s?\?)+\s?\)`)
	redis  = regexp.MustCompile(`^\*\d{1,7}\r\n\$\d{1,9}\r\n([A-Za-z.]{2,24})\r\n`)
)

// redisCall lit le nom de la commande. Ses clés et ses valeurs sont ignorées.
func redisCall(b []byte) string {
	m := redis.FindSubmatch(b[:min(len(b), 64)])
	if m == nil {
		return ""
	}
	return strings.ToUpper(string(m[1]))
}

// each parcourt les messages Postgres présents dans un paquet.
func eachPostgres(b []byte, do func(kind byte, body []byte) bool) {
	for len(b) >= 5 {
		n := int(binary.BigEndian.Uint32(b[1:]))
		if n < 4 || n > 1<<30 {
			return
		}
		end := min(len(b), 1+n)
		if !do(b[0], b[5:max(5, end)]) || 1+n >= len(b) {
			return
		}
		b = b[1+n:]
	}
}

// postgresCall lit la requête envoyée. Les requêtes préparées ne donnent leur
// texte qu'une fois : names le garde pour les fois suivantes.
func postgresCall(b []byte, names map[string]string) (sql string, call bool) {
	eachPostgres(b, func(kind byte, body []byte) bool {
		switch kind {
		case 'Q':
			text, _, _ := bytes.Cut(body, []byte{0})
			sql, call = veil(string(text), "'"), true
		case 'P':
			name, rest, _ := bytes.Cut(body, []byte{0})
			text, _, _ := bytes.Cut(rest, []byte{0})
			sql, call = veil(string(text), "'"), true
			if len(names) < 500 {
				names[string(name)] = sql
			}
		case 'B':
			_, rest, _ := bytes.Cut(body, []byte{0})
			name, _, _ := bytes.Cut(rest, []byte{0})
			if known := names[string(name)]; !call || known != "" {
				sql = known
			}
			call = true
		case 'E':
			call = true
		}
		return true
	})
	return sql, call
}

func postgresFailed(b []byte) (failed bool) {
	eachPostgres(b, func(kind byte, _ []byte) bool {
		failed = failed || kind == 'E'
		return !failed
	})
	return failed
}

func isPostgresStart(b []byte) bool {
	return len(b) >= 8 && (binary.BigEndian.Uint32(b[4:]) == 0x00030000 || binary.BigEndian.Uint32(b[4:]) == 80877103)
}

// isMySQLHello reconnaît l'accueil d'un serveur MySQL ou MariaDB.
func isMySQLHello(b []byte) bool {
	return len(b) > 20 && b[3] == 0 && b[4] == 10 && int(b[0])|int(b[1])<<8|int(b[2])<<16 >= len(b)-4 && b[5] >= '0' && b[5] <= '9'
}

// mysqlCall lit une commande. Un ordre préparé ne porte ensuite qu'un numéro.
func mysqlCall(b []byte, names map[string]string) (sql string, prepare, call bool) {
	if len(b) < 5 || b[3] != 0 {
		return "", false, false
	}
	body := b[5:]
	switch b[4] {
	case 0x03, 0x16:
		for len(body) > 0 && body[0] < ' ' && body[0] != '\n' && body[0] != '\t' && body[0] != '\r' { // attributs de requête
			body = body[1:]
		}
		return veil(string(body), `'"`), b[4] == 0x16, true
	case 0x17:
		if len(body) < 4 {
			return "", false, true
		}
		return names[string(body[:4])], false, true
	}
	return "", false, false // ping, fermeture, choix de la base
}

func mysqlFailed(b []byte) bool { return len(b) > 4 && b[4] == 0xff }

// mysqlPrepared rend le numéro donné par le serveur à un ordre préparé.
func mysqlPrepared(b []byte) string {
	if len(b) < 9 || b[4] != 0 {
		return ""
	}
	return string(b[5:9])
}

// verb est le premier mot d'une requête : SELECT, INSERT…
func verb(sql string) string {
	w, _, _ := strings.Cut(sql, " ")
	return strings.ToUpper(clip(w, 16))
}
