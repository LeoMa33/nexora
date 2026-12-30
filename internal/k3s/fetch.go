// Package k3s installe K3s sur un serveur. Il tourne dans des conteneurs
// jetables : l'un télécharge sans aucun droit, l'autre agit sur le serveur sans
// parler à Internet.
package k3s

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"github.com/LeoMa33/nexora/internal/core"
)

// Version est celle que cette version de Nexora installe, ni plus ni moins.
const Version = "v1.37.4+k3s1"

const (
	// Bay est le dossier du serveur où attend le téléchargement, et Inside le
	// même vu du conteneur qui télécharge.
	Bay    = "/var/lib/nexora/k3s"
	Inside = "/depot"

	program = "k3s"
	script  = "install.sh"
)

type part struct{ name, url, sum string }

func parts(arch string) ([]part, error) {
	tag := url.PathEscape(Version)
	release := "https://github.com/k3s-io/k3s/releases/download/" + tag
	bin := map[string]part{
		"amd64": {program, release + "/k3s", "ad6b0a993104a25431e33689048daa021c446e0dbe084da22ab3efe4cea65107"},
		"arm64": {program, release + "/k3s-arm64", "01b36617b995c4f796072a711c52eb82631cb7340e0de07884b80ff6125118f0"},
	}[arch]
	if bin.name == "" {
		return nil, core.Refusal("K3s n'est pas prévu pour ce processeur (" + arch + ").")
	}
	return []part{bin, {script, "https://raw.githubusercontent.com/k3s-io/k3s/" + tag + "/install.sh", "ed01f89fd977bf20ac1516bbebf8370bf3ddbaa55dac8aba610956a4c78cc00b"}}, nil
}

// Fetch télécharge K3s et vérifie son empreinte.
func Fetch(ctx context.Context, dir string) error {
	list, err := parts(runtime.GOARCH)
	if err != nil {
		return err
	}
	for _, p := range list {
		file := filepath.Join(dir, p.name)
		if check(file, p.sum) == nil {
			continue
		}
		if err := download(ctx, p, file); err != nil {
			return fmt.Errorf("télécharger %s : %w", p.name, err)
		}
	}
	return nil
}

func check(file, want string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("empreinte inattendue : %s", got)
	}
	return nil
}

func download(ctx context.Context, p part, file string) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("réponse %s", res.Status)
	}
	tmp := file + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	_, err = io.Copy(f, io.LimitReader(res.Body, 1<<30))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = check(tmp, p.sum)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	return err
}
