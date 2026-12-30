package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/distribution/reference"

	"github.com/LeoMa33/nexora/internal/core"
)

// config est la partie utile de la description d'une image.
type config struct {
	Config struct {
		ExposedPorts map[string]struct{}
		Labels       map[string]string
		Healthcheck  *struct {
			Test                           []string
			Interval, Timeout, StartPeriod time.Duration
			Retries                        int
		}
	} `json:"config"`
}

// Facts lit dans son registre ce qu'une image annonce, sans la télécharger.
func Facts(ctx context.Context, c *http.Client, q core.ImageQuery) (core.ImageFacts, error) {
	out := core.ImageFacts{Ports: []int{}}
	n, err := reference.ParseNormalizedNamed(q.Image)
	if err != nil {
		return out, core.Refusal("Le nom de l'image n'est pas valable.")
	}
	host := reference.Domain(n)
	if host == Hub {
		host = hubHost
	}
	return factsAt(ctx, &session{client: c, auth: q.Auth}, "https://"+host+"/v2/"+reference.Path(n), refOf(n))
}

func refOf(n reference.Named) string {
	if d, ok := n.(reference.Digested); ok {
		return d.Digest().String()
	}
	if t, ok := reference.TagNameOnly(n).(reference.Tagged); ok {
		return t.Tag()
	}
	return "latest"
}

func factsAt(ctx context.Context, s *session, base, ref string) (core.ImageFacts, error) {
	out := core.ImageFacts{Ports: []int{}}
	var m manifest
	if _, err := s.manifest(ctx, base+"/manifests/"+url.PathEscape(ref), &m); err != nil {
		return out, err
	}
	if len(m.Manifests) > 0 {
		i := slices.IndexFunc(m.Manifests, func(x struct {
			Digest   string `json:"digest"`
			Platform struct {
				Arch string `json:"architecture"`
				OS   string `json:"os"`
			} `json:"platform"`
		}) bool {
			return x.Platform.OS == "linux" && x.Platform.Arch == runtime.GOARCH
		})
		if i < 0 {
			return out, core.Refusal("Cette image n'existe pas pour ce serveur (" + runtime.GOARCH + ").")
		}
		ref := m.Manifests[i].Digest
		m = manifest{}
		if _, err := s.manifest(ctx, base+"/manifests/"+ref, &m); err != nil {
			return out, err
		}
	}
	address, err := url.Parse(base + "/blobs/" + m.Config.Digest)
	if err != nil {
		return out, err
	}
	var c config
	if _, err := s.get(ctx, address, &c); err != nil {
		return out, err
	}
	for p := range c.Config.ExposedPorts {
		number, protocol, _ := strings.Cut(p, "/")
		if n, err := strconv.Atoi(number); err == nil && (protocol == "" || protocol == "tcp") {
			out.Ports = append(out.Ports, n)
		}
	}
	slices.Sort(out.Ports)
	out.Revision = c.Config.Labels["org.opencontainers.image.revision"]
	if h := c.Config.Healthcheck; h != nil && len(h.Test) > 1 && h.Test[0] != "NONE" {
		out.Health = &core.Health{Test: h.Test, Interval: h.Interval, Timeout: h.Timeout, StartPeriod: h.StartPeriod, Retries: h.Retries}
	}
	return out, nil
}

// ServeFacts lit plusieurs images à la fois. Comme Serve, il tourne dans un
// conteneur à part, seul à avoir accès à Internet.
func ServeFacts(ctx context.Context, in io.Reader, out io.Writer) error {
	var list []core.ImageQuery
	if err := json.NewDecoder(in).Decode(&list); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	answers := make([]core.ImageFacts, len(list))
	turn := make(chan struct{}, 6)
	var group sync.WaitGroup
	for i, q := range list {
		group.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			a, err := Facts(ctx, &http.Client{Timeout: 15 * time.Second}, q)
			var refusal core.Refusal
			if errors.As(err, &refusal) {
				a.Refused = refusal.Error()
			} else if err != nil {
				a.Refused = "Le registre a donné une réponse illisible."
			}
			answers[i] = a
		})
	}
	group.Wait()
	return json.NewEncoder(out).Encode(answers)
}
