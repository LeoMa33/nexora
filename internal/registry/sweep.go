package registry

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/distribution/reference"
	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

const blobDir = "docker/registry/v2/blobs/sha256"

var (
	digestText = regexp.MustCompile(`sha256:[0-9a-f]{64}`)
	version    = regexp.MustCompile(`\s(\S+)\s*$`)
	major      = regexp.MustCompile(`^v?(\d+)\.`)
)

// IsServer dit si une image est celle d'un registre, et non d'un outil autour.
func IsServer(image string) bool {
	n, err := reference.ParseNormalizedNamed(image)
	return err == nil && slices.Contains([]string{"library/registry", "distribution/distribution"}, reference.Path(n))
}

// InUse liste les empreintes dont les services se servent ou se sont servis.
func InUse(services []core.Service) []string {
	seen := map[string]bool{}
	for _, s := range services {
		texts := []string{s.Digest, s.Image, s.Previous}
		for _, r := range s.Releases {
			texts = append(texts, r.Digest, r.Image)
		}
		for _, t := range texts {
			if d := digestText.FindString(t); d != "" {
				seen[d] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// Room dit où un registre range ses images, d'après sa configuration et les
// variables qui la remplacent.
func Room(config []byte, env []string) (string, error) {
	var c struct {
		Storage map[string]any `yaml:"storage"`
	}
	if err := yaml.Unmarshal(config, &c); err != nil {
		return "", core.Refusal("La configuration de ce registre est illisible.")
	}
	const prefix = "REGISTRY_STORAGE"
	root := "/var/lib/registry"
	if f, ok := c.Storage["filesystem"].(map[string]any); ok {
		if s, ok := f["rootdirectory"].(string); ok && s != "" {
			root = s
		}
	}
	drivers := []string{"filesystem", "s3", "azure", "gcs", "swift", "oss", "inmemory"}
	used := ""
	for _, d := range drivers[1:] {
		if _, ok := c.Storage[d]; ok {
			used = d
		}
	}
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		switch {
		case name == prefix && value != "":
			used = value
		case name == prefix+"_FILESYSTEM_ROOTDIRECTORY" && value != "":
			root = value
		default:
			for _, d := range drivers[1:] {
				if strings.HasPrefix(name, prefix+"_"+strings.ToUpper(d)+"_") {
					used = d
				}
			}
		}
	}
	if used != "" && used != "filesystem" {
		return "", core.Refusal("Ce registre range ses images hors du serveur (" + used + "). Nexora ne sait nettoyer qu'un registre qui les garde dans un volume ou un dossier.")
	}
	return filepath.Clean(root), nil
}

// Safe dit si une version du registre sait retirer les images sans étiquette :
// la version 2 y perd les images prévues pour plusieurs types de processeur.
func Safe(text string) (name string, ok bool) {
	if m := version.FindStringSubmatch(strings.TrimSpace(text)); m != nil {
		name = m[1]
	}
	m := major.FindStringSubmatch(name)
	if m == nil {
		return name, false
	}
	n, _ := strconv.Atoi(m[1])
	return name, n >= 3
}

// ReadSweep lit ce que le registre annonce vouloir supprimer.
func ReadSweep(text string) (blobs, images []string) {
	blobs, images = []string{}, []string{}
	repo := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		digest := digestText.FindString(line)
		switch {
		case strings.HasPrefix(line, "blob eligible for deletion: "):
			blobs = append(blobs, digest)
		case strings.HasPrefix(line, "manifest eligible for deletion: "):
			// La version 3 donne le chemin : {equipe/site sha256:… [étiquettes]}.
			rest := strings.TrimPrefix(strings.TrimPrefix(line, "manifest eligible for deletion: "), "{")
			if name, _, ok := strings.Cut(rest, " "); ok {
				repo = name
			}
			images = append(images, repo+"@"+digest)
		case line != "" && !strings.ContainsAny(line, " :="):
			repo = line
		}
	}
	return blobs, images
}

// Measure est la réponse du conteneur qui pèse des morceaux d'image.
type Measure struct{ Asked, Total int64 }

// ServeMeasure pèse les morceaux donnés sur l'entrée, un par ligne, et le tout.
func ServeMeasure(root string, in io.Reader, out io.Writer) error {
	var m Measure
	asked := map[string]bool{}
	for lines := bufio.NewScanner(in); lines.Scan(); {
		if d := digestText.FindString(lines.Text()); d != "" {
			asked[strings.TrimPrefix(d, "sha256:")] = true
		}
	}
	err := filepath.WalkDir(filepath.Join(root, blobDir), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil // registre vide, ou fichier parti entre-temps
		}
		if err != nil || d.IsDir() || d.Name() != "data" {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		m.Total += info.Size()
		if asked[filepath.Base(filepath.Dir(path))] {
			m.Asked += info.Size()
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("peser les images : %w", err)
	}
	return json.NewEncoder(out).Encode(m)
}
