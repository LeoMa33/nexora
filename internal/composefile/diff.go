package composefile

import (
	"regexp"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	around = 2
	masked = "valeur masquée"
)

var pair = regexp.MustCompile(`^(\s*(?:-\s*)?["']?)([A-Za-z_][\w.-]*)(["']?\s*[:=]\s*)(.+)$`)

// Diff compare deux versions d'un fichier, sans montrer de valeur sensible.
func Diff(old, now string) []core.DiffLine {
	a, b := lines(old), lines(now)
	out := []core.DiffLine{}
	ha, hb := hide(a), hide(b)
	from, end := 0, 0
	for from < len(a) && from < len(b) && a[from] == b[from] {
		from++
	}
	for end < len(a)-from && end < len(b)-from && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	a, b = a[:len(a)-end], b[:len(b)-end]
	// La plus longue suite commune : un fichier Compose fait quelques centaines
	// de lignes, et seule la partie qui change est comparée.
	x, y := a[from:], b[from:]
	common := make([][]int, len(x)+1)
	for i := range common {
		common[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	add := func(kind, text string) { out = append(out, core.DiffLine{Kind: kind, Text: text}) }
	for i := range from {
		add("same", ha[i])
	}
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			add("same", ha[from+i])
			i, j = i+1, j+1
		case i < len(x) && (j == len(y) || common[i+1][j] >= common[i][j+1]):
			add("old", ha[from+i])
			i++
		default:
			add("new", hb[from+j])
			j++
		}
	}
	for i := len(ha) - end; i < len(ha); i++ {
		add("same", ha[i])
	}
	return shorten(out)
}

// shorten ne garde que les lignes proches d'un changement.
func shorten(list []core.DiffLine) []core.DiffLine {
	near := make([]bool, len(list))
	for i, l := range list {
		if l.Kind != "same" {
			for k := max(0, i-around); k <= min(len(list)-1, i+around); k++ {
				near[k] = true
			}
		}
	}
	out := []core.DiffLine{}
	for i, l := range list {
		switch {
		case near[i]:
			out = append(out, l)
		case i > 0 && near[i-1]:
			out = append(out, core.DiffLine{Kind: "gap"})
		}
	}
	if n := len(out); n > 0 && out[n-1].Kind == "gap" {
		out = out[:n-1]
	}
	return out
}

func lines(s string) []string {
	return strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
}

// hide masque les valeurs sensibles, y compris la suite d'une valeur écrite sur
// plusieurs lignes.
func hide(list []string) []string {
	out := make([]string, len(list))
	block := -1 // retrait de la valeur masquée en cours
	for i, l := range list {
		out[i] = l
		indent := len(l) - len(strings.TrimLeft(l, " "))
		if block >= 0 {
			if t := strings.TrimSpace(l); t == "" || indent > block || indent == block && strings.HasPrefix(t, "- ") {
				out[i] = strings.Repeat(" ", indent) + masked
				continue
			}
			block = -1
		}
		if t := strings.TrimSpace(l); (t == "command:" || t == "entrypoint:") && core.HidesSecret(inside(list[i+1:], indent)) {
			block = indent
			continue
		}
		m := pair.FindStringSubmatch(l)
		if m == nil {
			if core.IsSensitive("", strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- ")), `"'`)) {
				out[i] = strings.Repeat(" ", indent) + masked
			}
			continue
		}
		bare := strings.Trim(strings.TrimSpace(m[4]), `"'`)
		// « [ » et « { » ouvrent une liste, qui peut contenir n'importe quoi.
		listed := strings.HasPrefix(bare, "[") || strings.HasPrefix(bare, "{")
		if reference.MatchString(bare) || !core.IsSensitive(m[2], bare) && !(listed && core.HidesSecret([]string{bare})) &&
			!(m[2] == "command" && core.HidesSecret([]string{bare})) {
			continue
		}
		out[i], block = m[1]+m[2]+m[3]+masked, indent
	}
	return out
}

// inside donne les lignes plus en retrait qui suivent.
func inside(list []string, indent int) []string {
	for i, l := range list {
		if t := strings.TrimLeft(l, " "); t != "" && len(l)-len(t) <= indent && !strings.HasPrefix(t, "- ") {
			return list[:i]
		}
	}
	return list
}
