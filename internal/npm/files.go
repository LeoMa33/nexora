package npm

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

// Folders réunit les redirections actives, un fichier chacune. Les lire évite
// de demander un identifiant. Seuls les noms, les adresses et les ports en
// sortent : ces fichiers peuvent aussi contenir des réglages privés.
var Folders = []string{"/data/nginx/proxy_host", "/data/nginx/stream", "/data/nginx/custom"}

// Parse lit une archive de ces dossiers.
func Parse(archive io.Reader) ([]core.Route, error) {
	var out []core.Route
	files := tar.NewReader(archive)
	for {
		h, err := files.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || path.Ext(h.Name) != ".conf" {
			continue
		}
		text, err := io.ReadAll(files)
		if err != nil {
			return nil, err
		}
		out = append(out, parseFile(string(text))...)
	}
}

var (
	names     = regexp.MustCompile(`(?m)^\s*server_name\s+([^;]+);`)
	serverSet = regexp.MustCompile(`(?m)^\s*set\s+\$server\s+"?([^";\s]+)"?\s*;`)
	portSet   = regexp.MustCompile(`(?m)^\s*set\s+\$port\s+"?(\d+)"?\s*;`)
	pass      = regexp.MustCompile(`(?m)^\s*proxy_pass\s+(?:https?://)?(\[[^\]]+\]|[^:/;\s$]+):(\d+)`)
	listen    = regexp.MustCompile(`(?m)^\s*listen\s+(\d+)`)
	mainBlock = regexp.MustCompile(`(?m)^\s*include\s+conf\.d/include/proxy\.conf;`)
)

// Routes lit les redirections par un programme, là où ses fichiers ne se copient pas.
func (a API) Routes(ctx context.Context) ([]core.Route, error) {
	files, out := map[string]string{}, []core.Route{}
	if err := a.run(ctx, readFiles, nil, &files); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if slices.Contains(Folders, path.Dir(name)) {
			out = append(out, parseFile(files[name])...)
		}
	}
	return out, nil
}

// parseFile lit une redirection : sa cible principale, puis celles des
// chemins particuliers.
func parseFile(text string) []core.Route {
	var out []core.Route
	entries := []string{}
	if m := names.FindStringSubmatch(text); m != nil {
		entries = strings.Fields(m[1])
	} else if m := listen.FindStringSubmatch(text); m != nil {
		entries = []string{":" + m[1]}
	}
	add := func(host, port string) {
		n, _ := strconv.Atoi(port)
		host = strings.Trim(host, "[]")
		if !slices.ContainsFunc(out, func(r core.Route) bool { return r.Host == host && r.Port == n }) {
			out = append(out, core.Route{Entries: entries, Host: host, Port: n})
		}
	}
	servers, ports := serverSet.FindAllStringSubmatch(text, -1), portSet.FindAllStringSubmatch(text, -1)
	// Sans ce bloc, la cible principale est écrite mais jamais utilisée. Une
	// nouvelle version à l'essai s'y ajoute.
	for i := range min(len(servers), len(ports)) {
		if mainBlock.MatchString(text) {
			add(servers[i][1], ports[i][1])
		}
	}
	for _, m := range pass.FindAllStringSubmatch(text, -1) {
		add(m[1], m[2])
	}
	return out
}
