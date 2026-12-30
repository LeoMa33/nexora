// Package tidy efface un service des fichiers de stack gardés sur le serveur.
// Il tourne dans un conteneur jetable qui ne voit que ce dossier.
package tidy

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"go.yaml.in/yaml/v3"
)

// Dir est le dossier des fichiers de stack dans ce conteneur.
const Dir = "/stacks"

// Run retire un service du fichier de sa stack et de ses anciennes versions.
// Un fichier qui n'en décrit plus aucun disparaît.
func Run(dir, stack, service string) error {
	old := regexp.MustCompile(`^` + regexp.QuoteMeta(stack) + `\.\d{4}-\d{2}-\d{2}-\d{6}\.yml$`)
	files := []string{filepath.Join(dir, stack+".yml")}
	list, err := os.ReadDir(filepath.Join(dir, "anciens"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, f := range list {
		if old.MatchString(f.Name()) {
			files = append(files, filepath.Join(dir, "anciens", f.Name()))
		}
	}
	for _, f := range files {
		err = errors.Join(err, clean(f, service))
	}
	return err
}

func clean(file, service string) error {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	services := value(doc.Content[0], "services")
	if services == nil || !drop(services, service) {
		return nil
	}
	if len(services.Content) == 0 {
		return os.Remove(file)
	}
	if data, err = yaml.Marshal(&doc); err != nil {
		return err
	}
	// Remplacer d'un coup : une coupure ne laisse pas un fichier à moitié écrit.
	if err := os.WriteFile(file+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func value(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func drop(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}
