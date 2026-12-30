// Package sealing confie à l'agent la valeur de secrets Swarm. Swarm ne les rend
// qu'à un service : une tâche unique les lit et les chiffre pour une clé que
// l'agent vient de créer et ne garde qu'en mémoire.
package sealing

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/nacl/box"
)

// Dir est le dossier où la tâche trouve les secrets.
const Dir = "/run/secrets"

// Un journal coupe les lignes trop longues : le texte est rendu en morceaux.
const width = 8000

// Key ouvre ce que la tâche a chiffré.
type Key struct{ public, private *[32]byte }

func NewKey() (Key, error) {
	public, private, err := box.GenerateKey(rand.Reader)
	return Key{public, private}, err
}

// Public est la moitié à donner à la tâche.
func (k Key) Public() string { return base64.StdEncoding.EncodeToString(k.public[:]) }

// Serve chiffre tous les fichiers du dossier des secrets.
func Serve(public string, out io.Writer) error { return seal(Dir, public, out) }

func seal(dir, public string, out io.Writer) error {
	raw, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(raw) != 32 {
		return errors.New("clé illisible")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	all := map[string][]byte{}
	for _, f := range files {
		value, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return err
		}
		all[f.Name()] = value
	}
	plain, err := json.Marshal(all)
	if err != nil {
		return err
	}
	closed, err := box.SealAnonymous(nil, plain, (*[32]byte)(raw), rand.Reader)
	if err != nil {
		return err
	}
	text := base64.StdEncoding.EncodeToString(closed)
	for len(text) > 0 {
		n := min(width, len(text))
		if _, err := fmt.Fprintln(out, text[:n]); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

// Open relit la réponse de la tâche.
func (k Key) Open(text string) (map[string][]byte, error) {
	closed, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	if err != nil {
		return nil, errors.New("réponse illisible")
	}
	plain, ok := box.OpenAnonymous(nil, closed, k.public, k.private)
	if !ok {
		return nil, errors.New("réponse chiffrée pour une autre clé")
	}
	out := map[string][]byte{}
	return out, json.Unmarshal(plain, &out)
}
