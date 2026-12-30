package swarm

import (
	"errors"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestNPMProblem(t *testing.T) {
	body := func(m string) string { return `{"error":{"code":400,"message":"` + m + `"}}` }
	for _, m := range []string{"Token has expired", "jwt malformed", "invalid signature"} {
		if !errors.Is(npmProblem(400, body(m), true), core.ErrLogin) {
			t.Errorf("%s : l'accès expiré n'est pas reconnu", m)
		}
	}
	for m, want := range map[string]string{
		"Invalid email or password":                  "mot de passe",
		"a.fr is already in use":                     "a.fr est déjà utilisé",
		"Cloudflare rejected the API token. Check":   "Cloudflare",
		"Certbot failed: token ABC could not verify": "Certbot",
	} {
		err := npmProblem(400, body(m), true)
		if errors.Is(err, core.ErrLogin) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s : %v", m, err)
		}
	}
}
