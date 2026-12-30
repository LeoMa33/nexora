// Package registry liste les versions d'une image dans son registre et garde
// les identifiants des registres privés.
package registry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/distribution/reference"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	Hub      = "docker.io"
	hubHost  = "registry-1.docker.io"
	maxPages = 10
	maxTags  = 3000
	maxBody  = 8 << 20
)

// HostOf donne le registre d'une image : « docker.io » si elle n'en nomme pas.
func HostOf(image string) (string, error) {
	n, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", core.Refusal("Le nom de l'image n'est pas valable.")
	}
	return reference.Domain(n), nil
}

// Versions demande au registre la liste des versions d'une image.
func Versions(ctx context.Context, c *http.Client, q core.ImageQuery) (core.Versions, error) {
	out := core.Versions{Versions: []string{}}
	n, err := reference.ParseNormalizedNamed(q.Image)
	if err != nil {
		return out, core.Refusal("Le nom de l'image n'est pas valable.")
	}
	host := reference.Domain(n)
	if host == Hub {
		host = hubHost
	}
	next := &url.URL{Scheme: "https", Host: host, Path: "/v2/" + reference.Path(n) + "/tags/list", RawQuery: "n=1000"}
	s := session{client: c, auth: q.Auth}
	for page := 0; next != nil; page++ {
		if page == maxPages || len(out.Versions) >= maxTags {
			out.Partial = true
			break
		}
		var body struct{ Tags []string }
		link, err := s.get(ctx, next, &body)
		if err != nil {
			return out, err
		}
		out.Versions = append(out.Versions, body.Tags...)
		next, err = follow(next, link)
		if err != nil {
			return out, err
		}
	}
	Sort(out.Versions)
	if len(out.Versions) > maxTags {
		out.Versions, out.Partial = out.Versions[:maxTags], true
	}
	return out, nil
}

type session struct {
	client *http.Client
	auth   *core.RegistryAuth
	header string
}

func (s *session) get(ctx context.Context, u *url.URL, into any) (string, error) {
	res, err := s.send(ctx, http.MethodGet, u.String(), "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if err := s.judge(res); err != nil || into == nil {
		return "", err
	}
	return res.Header.Get("Link"), json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(into)
}

// manifest lit le contenu d'une version et son empreinte.
func (s *session) manifest(ctx context.Context, address string, into any) (string, error) {
	res, err := s.send(ctx, http.MethodGet, address, manifestsOK)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if err := s.judge(res); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b)), json.Unmarshal(b, into)
}

func (s *session) delete(ctx context.Context, address string) (int, error) {
	res, err := s.send(ctx, http.MethodDelete, address, "")
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}

// send se connecte si le registre le demande, puis renvoie sa réponse.
func (s *session) send(ctx context.Context, method, address, accept string) (*http.Response, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, address, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if s.header != "" {
			req.Header.Set("Authorization", s.header)
		}
		res, err := s.client.Do(req)
		if err != nil {
			return nil, core.Refusal("Le registre " + req.URL.Host + " ne répond pas. Vous pouvez écrire la version à la main.")
		}
		if res.StatusCode != http.StatusUnauthorized || try > 0 {
			return res, nil
		}
		challenge := res.Header.Get("WWW-Authenticate")
		res.Body.Close()
		if err := s.login(ctx, challenge); err != nil {
			return nil, err
		}
	}
}

func (s *session) judge(res *http.Response) error {
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return s.denied()
	case http.StatusTooManyRequests:
		return core.Refusal("Le registre limite les demandes. Réessayez dans quelques minutes.")
	}
	return core.Refusal("Le registre a répondu " + res.Status + ".")
}

func (s *session) denied() error {
	if s.auth != nil {
		return core.Refusal("Image introuvable, ou identifiants refusés par le registre.")
	}
	return core.Refusal("Image introuvable, ou privée. Pour une image privée, ajoutez son registre sur la page « Registres ».")
}

var param = regexp.MustCompile(`([a-z]+)="([^"]*)"`)

// login répond à la demande d'authentification du registre.
func (s *session) login(ctx context.Context, challenge string) error {
	kind, rest, _ := strings.Cut(challenge, " ")
	if strings.EqualFold(kind, "Basic") {
		if s.auth == nil {
			return s.denied()
		}
		req := http.Request{Header: http.Header{}}
		req.SetBasicAuth(s.auth.Username, s.auth.Password)
		s.header = req.Header.Get("Authorization")
		return nil
	}
	if !strings.EqualFold(kind, "Bearer") {
		return s.denied()
	}
	p := map[string]string{}
	for _, m := range param.FindAllStringSubmatch(rest, -1) {
		p[m[1]] = m[2]
	}
	realm, err := url.Parse(p["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return core.Refusal("Le registre demande une connexion que Nexora ne connaît pas.")
	}
	q := realm.Query()
	for _, k := range []string{"service", "scope"} {
		if p[k] != "" {
			q.Set(k, p[k])
		}
	}
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return err
	}
	if s.auth != nil {
		req.SetBasicAuth(s.auth.Username, s.auth.Password)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return core.Refusal("Le registre ne répond pas à la demande de connexion.")
	}
	defer res.Body.Close()
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body) != nil {
		return s.denied()
	}
	s.header = "Bearer " + cmp.Or(body.Token, body.AccessToken)
	return nil
}

// follow lit l'en-tête Link. Une page suivante reste toujours sur le même
// registre, pour ne jamais envoyer les identifiants ailleurs.
func follow(from *url.URL, link string) (*url.URL, error) {
	target, rest, ok := strings.Cut(strings.TrimPrefix(link, "<"), ">")
	if link == "" || !ok || !strings.Contains(rest, "next") {
		return nil, nil
	}
	next, err := from.Parse(target)
	if err != nil || next.Host != from.Host || next.Scheme != from.Scheme {
		return nil, errors.New("page suivante du registre refusée")
	}
	return next, nil
}

var (
	number = regexp.MustCompile(`\d+`)
	draft  = regexp.MustCompile(`(?i)(alpha|beta|rc|dev|nightly|preview|canary|snapshot|pre)`)
)

type rank struct {
	tag     string
	class   int
	numbers []int
}

// Sort place « latest » en premier, puis les versions numérotées de la plus
// haute à la plus basse, les versions d'essai, puis le reste. À numéro égal, la plus courte d'abord.
func Sort(tags []string) {
	ranks := make([]rank, len(tags))
	for i, t := range tags {
		r := rank{tag: t, class: 3}
		body := strings.TrimPrefix(t, "v")
		switch {
		case t == "latest":
			r.class = 0
		case body != "" && body[0] >= '0' && body[0] <= '9' && !(len(body) >= 12 && !strings.Contains(body, ".")):
			if r.class = 1; draft.MatchString(body) {
				r.class = 2
			}
			head, _, _ := strings.Cut(body, "-")
			for _, n := range number.FindAllString(head, 6) {
				v, _ := strconv.Atoi(n)
				r.numbers = append(r.numbers, v)
			}
		}
		ranks[i] = r
	}
	slices.SortStableFunc(ranks, func(a, b rank) int {
		return cmp.Or(cmp.Compare(a.class, b.class), slices.Compare(b.numbers, a.numbers), cmp.Compare(len(a.tag), len(b.tag)), cmp.Compare(a.tag, b.tag))
	})
	for i, r := range ranks {
		tags[i] = r.tag
	}
}

// Answer est ce que le conteneur « versions » écrit pour l'agent.
type Answer struct {
	core.Versions
	Refused string `json:"refused,omitempty"`
}

// Serve lit une demande, interroge le registre et écrit la réponse. L'agent
// n'a pas accès à Internet : il lance ce rôle dans un conteneur à part, qui
// n'a accès ni à Docker ni aux réseaux de Nexora.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var q core.ImageQuery
	if err := json.NewDecoder(in).Decode(&q); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var a Answer
	var refusal core.Refusal
	v, err := Versions(ctx, &http.Client{Timeout: 15 * time.Second}, q)
	if a.Versions = v; errors.As(err, &refusal) {
		a.Refused = refusal.Error()
	} else if err != nil {
		a.Refused = "Le registre a donné une réponse illisible."
	}
	return json.NewEncoder(out).Encode(a)
}
