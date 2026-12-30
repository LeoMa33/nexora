// Package flaws cherche les failles connues des images en service, avec Trivy.
package flaws

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Dir est le dossier de travail, partagé un moment avec Trivy.
	Dir    = "/failles"
	Image  = Dir + "/image.tar"
	Report = Dir + "/rapport.json"
	Cache  = Dir + "/cache"

	maxFlaws = 300
)

// Serve tourne dans un conteneur jetable : « put » dépose l'image à lire et
// « sum » résume le rapport.
func Serve(args []string, in io.Reader, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "put":
		f, err := os.Create(Image)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, in)
		return errors.Join(err, f.Close())
	case len(args) == 1 && args[0] == "sum":
		f, err := os.Open(Report)
		if err != nil {
			return err
		}
		defer f.Close()
		s, err := Sum(f)
		return errors.Join(err, json.NewEncoder(out).Encode(s), os.Remove(Image), os.Remove(Report), os.RemoveAll(filepath.Join(Cache, "fanal")))
	}
	return errors.New("commande inconnue")
}

type report struct {
	Metadata struct {
		OS struct {
			Family string
			Name   string
			EOSL   bool
		}
	}
	Results []struct {
		Vulnerabilities []struct {
			VulnerabilityID  string
			PkgName          string
			InstalledVersion string
			FixedVersion     string
			PrimaryURL       string
			Title            string
			Severity         string
		}
	}
}

// Sum compte les failles et garde les plus graves, les corrigées d'abord.
func Sum(in io.Reader) (core.Scan, error) {
	var r report
	out := core.Scan{Flaws: []core.Flaw{}}
	if err := json.NewDecoder(in).Decode(&r); err != nil {
		return out, err
	}
	out.System = strings.TrimSpace(r.Metadata.OS.Family + " " + r.Metadata.OS.Name)
	out.Ended = r.Metadata.OS.EOSL
	out.Known = out.System != "" || len(r.Results) > 0
	order := []string{"critical", "high", "medium", "low"}
	seen := map[string]bool{}
	for _, x := range r.Results {
		for _, v := range x.Vulnerabilities {
			f := core.Flaw{
				ID: v.VulnerabilityID, Severity: strings.ToLower(v.Severity), Package: v.PkgName,
				Installed: v.InstalledVersion, Fixed: v.FixedVersion, Title: v.Title,
			}
			if strings.HasPrefix(v.PrimaryURL, "https://") {
				f.Link = v.PrimaryURL
			}
			key := f.ID + " " + f.Package + " " + f.Installed
			if seen[key] {
				continue
			}
			seen[key] = true
			switch f.Severity {
			case "critical":
				out.Critical++
			case "high":
				out.High++
			case "medium":
				out.Medium++
			default:
				f.Severity = "low"
				out.Low++
			}
			if f.Fixed != "" && (f.Severity == "critical" || f.Severity == "high") {
				out.Fixable++
			}
			out.Flaws = append(out.Flaws, f)
		}
	}
	slices.SortStableFunc(out.Flaws, func(a, b core.Flaw) int {
		return cmp.Or(
			cmp.Compare(slices.Index(order, a.Severity), slices.Index(order, b.Severity)),
			cmp.Compare(min(1, len(b.Fixed)), min(1, len(a.Fixed))),
			cmp.Compare(a.Package, b.Package),
		)
	})
	out.Flaws = out.Flaws[:min(len(out.Flaws), maxFlaws)]
	return out, nil
}
