// Package charts lit un dépôt d'applications Helm. Il tourne dans un conteneur
// jetable, seul à avoir Internet.
package charts

import (
	"archive/tar"
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"sigs.k8s.io/yaml"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	maxIndex    = 80 << 20 // certains dépôts publics dépassent 20 Mo
	maxEntry    = 8 << 20
	maxPackage  = 20 << 20
	maxValues   = 300_000
	maxVersions = 40
)

// Serve lit une demande, interroge le dépôt et écrit la réponse.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var q core.ChartQuery
	if err := json.NewDecoder(in).Decode(&q); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, core.ChartWait-5*time.Second)
	defer cancel()
	a, err := answer(ctx, q)
	if err != nil {
		a = core.ChartShelf{Error: explain(err)}
	}
	return json.NewEncoder(out).Encode(a)
}

func explain(err error) string {
	var said core.Refusal
	var network *url.Error
	switch {
	case errors.As(err, &said):
		return said.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "Ce dépôt met trop de temps à répondre."
	case errors.As(err, &network):
		return "Ce dépôt ne répond pas : " + network.Err.Error()
	}
	return "Ce dépôt a répondu d'une façon inattendue : " + err.Error()
}

// entry est une version dans l'index d'un dépôt.
type entry struct {
	Version     string   `json:"version"`
	App         string   `json:"appVersion"`
	Description string   `json:"description"`
	Deprecated  bool     `json:"deprecated"`
	Type        string   `json:"type"`
	URLs        []string `json:"urls"`
}

func answer(ctx context.Context, q core.ChartQuery) (core.ChartShelf, error) {
	out := core.ChartShelf{Charts: []core.ChartOffer{}}
	base := strings.TrimRight(q.Repo, "/") + "/"
	body, err := get(ctx, base+"index.yaml")
	if err != nil {
		return out, err
	}
	defer body.Close()
	var chosen *entry
	err = scan(io.LimitReader(body, maxIndex), func(name string, all []entry) {
		if q.Chart != "" {
			for i, e := range all {
				if name == q.Chart && chosen == nil && (e.Version == q.Version || q.Version == "") {
					chosen = &all[i]
				}
			}
			return
		}
		if len(all) == 0 || all[0].Deprecated || all[0].Type == "library" {
			return
		}
		o := core.ChartOffer{Name: name, Description: all[0].Description, Versions: []core.ChartVersion{}}
		for _, e := range all[:min(len(all), maxVersions)] {
			o.Versions = append(o.Versions, core.ChartVersion{Version: e.Version, App: e.App})
		}
		out.Charts = append(out.Charts, o)
	})
	if err != nil || q.Chart == "" {
		slices.SortFunc(out.Charts, func(a, b core.ChartOffer) int { return cmp.Compare(a.Name, b.Name) })
		return out, err
	}
	if chosen == nil || len(chosen.URLs) == 0 {
		return out, core.Refusal("Ce dépôt n'a pas cette version.")
	}
	at, err := url.Parse(base)
	if err != nil {
		return out, err
	}
	file, err := at.Parse(chosen.URLs[0])
	if err != nil {
		return out, err
	}
	if file.Scheme != "https" && file.Scheme != "http" {
		return out, core.Refusal("Ce dépôt range cette application ailleurs (" + file.Scheme + "). Ses réglages ne se lisent pas d'ici.")
	}
	pack, err := get(ctx, file.String())
	if err != nil {
		return out, err
	}
	defer pack.Close()
	out.Values, err = values(io.LimitReader(pack, maxPackage))
	return out, err
}

var client = &http.Client{Timeout: core.ChartWait}

func get(ctx context.Context, from string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nexora")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, core.Refusal("Il n'y a pas de dépôt Helm à cette adresse.")
		}
		return nil, fmt.Errorf("code %d", res.StatusCode)
	}
	return res.Body, nil
}

// scan lit l'index une application à la fois : le lire d'un bloc demanderait
// plusieurs centaines de mégaoctets de mémoire pour les plus gros dépôts.
func scan(in io.Reader, tell func(string, []entry)) error {
	r := bufio.NewReaderSize(in, 64<<10)
	first, err := r.Peek(1)
	if err != nil {
		return core.Refusal("Il n'y a pas de dépôt Helm à cette adresse.")
	}
	if first[0] == '{' {
		return whole(r, tell)
	}
	inside, found, indent := false, false, -1
	chunk := strings.Builder{}
	flush := func() error {
		if chunk.Len() == 0 {
			return nil
		}
		var one map[string][]entry
		err := yaml.Unmarshal([]byte(chunk.String()), &one)
		chunk.Reset()
		if err != nil {
			return core.Refusal("L'index de ce dépôt est illisible.")
		}
		for name, all := range one {
			sorted(all)
			tell(name, all)
		}
		return nil
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		text := strings.TrimRight(line, "\r\n")
		bare := strings.TrimLeft(text, " ")
		depth := len(text) - len(bare)
		switch {
		case bare == "" || bare[0] == '#':
		case depth == 0 && bare[0] != '-':
			if err := flush(); err != nil {
				return err
			}
			inside = strings.HasPrefix(bare, "entries:")
			found = found || inside
			indent = -1
		case inside:
			if indent < 0 {
				indent = depth
			}
			if depth == indent && bare[0] != '-' {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if inside && indent >= 0 {
			if chunk.Len()+len(line) > maxEntry {
				return core.Refusal("Une application de ce dépôt est trop volumineuse.")
			}
			chunk.WriteString(line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if !found {
		return core.Refusal("Il n'y a pas de dépôt Helm à cette adresse.")
	}
	return flush()
}

func whole(r io.Reader, tell func(string, []entry)) error {
	var index struct {
		Entries map[string][]entry `json:"entries"`
	}
	if err := json.NewDecoder(io.LimitReader(r, maxEntry)).Decode(&index); err != nil || index.Entries == nil {
		return core.Refusal("L'index de ce dépôt est illisible.")
	}
	for name, all := range index.Entries {
		sorted(all)
		tell(name, all)
	}
	return nil
}

// sorted met les versions finies les plus récentes d'abord, les essais après.
func sorted(all []entry) {
	v := func(e entry) string { return "v" + strings.TrimPrefix(e.Version, "v") }
	slices.SortStableFunc(all, func(a, b entry) int {
		x, y := v(a), v(b)
		if p, q := semver.Prerelease(x) != "", semver.Prerelease(y) != ""; p != q {
			if p {
				return 1
			}
			return -1
		}
		return semver.Compare(y, x)
	})
}

// values rend le fichier values.yaml de l'application, pas ceux des
// applications qu'elle embarque.
func values(in io.Reader) (string, error) {
	z, err := gzip.NewReader(in)
	if err != nil {
		return "", core.Refusal("Cette application n'est pas une archive lisible.")
	}
	t := tar.NewReader(io.LimitReader(z, 10*maxPackage))
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return "", nil // une application sans réglages
		}
		if err != nil {
			return "", err
		}
		if name := path.Clean(h.Name); path.Base(name) != "values.yaml" || strings.Count(name, "/") != 1 {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(t, maxValues+1))
		if err != nil {
			return "", err
		}
		if len(raw) > maxValues {
			return "", core.Refusal("Les réglages de cette application sont trop longs pour s'afficher.")
		}
		return string(raw), nil
	}
}
