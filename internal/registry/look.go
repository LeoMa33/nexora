package registry

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/distribution/reference"

	"github.com/LeoMa33/nexora/internal/core"
)

// Look donne l'empreinte de la première étiquette publiée parmi tags. Une simple
// question ne compte pas dans la limite de téléchargements de Docker Hub.
func Look(ctx context.Context, c *http.Client, image string, tags []string, auth *core.RegistryAuth, seen []string) (tag, digest, revision string, err error) {
	n, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", "", "", core.Refusal("Le nom de l'image n'est pas valable.")
	}
	host := reference.Domain(n)
	if host == Hub {
		host = hubHost
	}
	return lookAt(ctx, &session{client: c, auth: auth}, "https://"+host+"/v2/"+reference.Path(n), tags, seen)
}

func lookAt(ctx context.Context, s *session, base string, tags, seen []string) (tag, digest, revision string, err error) {
	for _, t := range tags {
		res, err := s.send(ctx, http.MethodHead, base+"/manifests/"+url.PathEscape(t), manifestsOK)
		if err != nil {
			return "", "", "", err
		}
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			continue
		}
		if err := s.judge(res); err != nil {
			return "", "", "", err
		}
		digest = res.Header.Get("Docker-Content-Digest")
		if digest == "" {
			return "", "", "", core.Refusal("Ce registre ne donne pas l'empreinte de ses images.")
		}
		if !slices.Contains(seen, digest) {
			// Une image sans origine connue reste utilisable.
			if f, err := factsAt(ctx, s, base, digest); err == nil {
				revision = f.Revision
			}
		}
		return t, digest, revision, nil
	}
	return "", "", "", nil
}
