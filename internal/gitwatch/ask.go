// Package gitwatch met un service à jour quand sa branche a produit une nouvelle
// image. Nexora ne construit rien : il attend que l'image soit publiée.
package gitwatch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/registry"
)

var isSha = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// Serve répond dans un conteneur jetable, seul à avoir accès à Internet.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var list []core.GitQuery
	if err := json.NewDecoder(in).Decode(&list); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	c := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("redirection refusée")
		}
		return nil
	}}
	answers := make([]core.GitAnswer, len(list))
	turn := make(chan struct{}, 6)
	var group sync.WaitGroup
	for i, q := range list {
		group.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			answers[i] = answer(ctx, c, q)
		})
	}
	group.Wait()
	return json.NewEncoder(out).Encode(answers)
}

func answer(ctx context.Context, c *http.Client, q core.GitQuery) (a core.GitAnswer) {
	sha, err := head(ctx, c, q)
	if err == nil {
		a.Commit.Sha = sha
		if sha != q.Known {
			a.Commit = describe(ctx, c, q, sha)
		}
		tags := []string{q.Follow}
		if q.Follow == core.EachPush {
			tags = []string{"sha-" + sha[:7], "sha-" + sha, sha[:7], sha}
		}
		var tag string
		if tag, a.Digest, a.Revision, err = registry.Look(ctx, c, q.Image, tags, q.Auth, q.Seen); tag != "" {
			a.Image = q.Image + ":" + tag
		}
	}
	var said core.Refusal
	if errors.As(err, &said) {
		a.Refused = said.Error()
	} else if err != nil {
		a.Refused = "Le dépôt ou le registre a donné une réponse illisible."
	}
	return a
}

// packet écrit une ligne du protocole de Git : sa longueur, puis son texte.
func packet(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// head demande au dépôt le dernier envoi d'une branche, comme le ferait Git.
// Tous les hébergeurs répondent à cette question, sans limite de demandes.
func head(ctx context.Context, c *http.Client, q core.GitQuery) (string, error) {
	ref := "refs/heads/" + q.Branch
	body := packet("command=ls-refs\n") + "0001" + packet("ref-prefix "+ref+"\n") + "0000"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.Address+"/git-upload-pack", strings.NewReader(body))
	if err != nil {
		return "", core.Refusal("L'adresse du dépôt n'est pas valable.")
	}
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Accept", "application/x-git-upload-pack-result")
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("User-Agent", "git/2.50 nexora")
	if q.Token != "" {
		req.SetBasicAuth("x-access-token", q.Token)
	}
	res, err := c.Do(req)
	if err != nil {
		return "", core.Refusal(req.URL.Host + " ne répond pas.")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		if q.Token != "" {
			return "", core.Refusal("Dépôt introuvable, ou jeton refusé. Il lui faut le droit de lire le contenu du dépôt.")
		}
		return "", core.Refusal("Dépôt introuvable, ou privé. Pour un dépôt privé, ajoutez un jeton de lecture.")
	default:
		return "", core.Refusal(req.URL.Host + " a répondu " + res.Status + ".")
	}
	return find(io.LimitReader(res.Body, 1<<20), ref)
}

func find(in io.Reader, ref string) (string, error) {
	r := bufio.NewReader(in)
	size := make([]byte, 4)
	for {
		if _, err := io.ReadFull(r, size); err != nil {
			break
		}
		n, err := strconv.ParseUint(string(size), 16, 16)
		if err != nil {
			return "", core.Refusal("Cette adresse n'est pas celle d'un dépôt Git.")
		}
		if n < 4 {
			continue
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(r, line); err != nil {
			break
		}
		// « empreinte refs/heads/main », parfois suivi d'attributs.
		if f := bytes.Fields(line); len(f) > 1 && string(f[1]) == ref && isSha.Match(f[0]) {
			return string(f[0]), nil
		}
	}
	return "", core.Refusal("La branche " + strings.TrimPrefix(ref, "refs/heads/") + " n'existe pas dans ce dépôt.")
}

// describe ajoute le titre d'un envoi quand GitHub le donne. S'il refuse,
// l'empreinte suffit.
func describe(ctx context.Context, c *http.Client, q core.GitQuery, sha string) core.Commit {
	out := core.Commit{Sha: sha}
	u, err := url.Parse(q.Address)
	if err != nil || u.Host != "github.com" {
		return out
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos"+strings.TrimSuffix(u.Path, ".git")+"/commits/"+sha, nil)
	if err != nil {
		return out
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if q.Token != "" {
		req.Header.Set("Authorization", "Bearer "+q.Token)
	}
	res, err := c.Do(req)
	if err != nil {
		return out
	}
	defer res.Body.Close()
	var x struct {
		Commit struct {
			Message   string
			Author    struct{ Name string }
			Committer struct{ Date time.Time }
		}
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&x) != nil {
		return out
	}
	title, _, _ := strings.Cut(x.Commit.Message, "\n")
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	out.Title, out.Author, out.At = title, x.Commit.Author.Name, x.Commit.Committer.Date
	return out
}
