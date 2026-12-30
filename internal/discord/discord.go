// Package discord publie les alertes dans un salon, par un webhook.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// endpoint ne change qu'à la construction d'une image de test.
var endpoint = "https://discord.com"

const (
	// MaxNotices est le nombre de blocs que Discord accepte par message.
	MaxNotices = 10
	maxTitle   = 150
	maxText    = 440 // dix blocs restent sous les 6 000 caractères permis
)

var webhook = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/api/(?:v\d{1,2}/)?webhooks/(\d{5,25})/([A-Za-z0-9_-]{20,200})/?(?:\?thread_id=(\d{5,25}))?$`)

// Valid dit si une adresse est bien celle d'un webhook Discord. Rien d'autre
// n'est jamais appelé.
func Valid(address string) bool { return webhook.MatchString(address) }

type embed struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Color       int    `json:"color"`
	Timestamp   string `json:"timestamp"`
}

type message struct {
	Username string  `json:"username"`
	Embeds   []embed `json:"embeds"`
	// Un nom de service ne doit prévenir personne par accident.
	AllowedMentions struct {
		Parse []string `json:"parse"`
	} `json:"allowed_mentions"`
}

var colors = map[core.Tone]int{core.ToneBad: 0xF2668B, core.ToneWarn: 0xF5BE3D, core.ToneGood: 0x5FD39A}

var markdown = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "~", "\\~", "`", "\\`", "|", "\\|", "[", "\\[", "<", "\\<")

func cut(s string, n int) string {
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return strings.TrimSpace(s)
}

func build(list []core.Notice) message {
	m := message{Username: "Nexora", Embeds: []embed{}}
	m.AllowedMentions.Parse = []string{}
	for _, n := range list {
		m.Embeds = append(m.Embeds, embed{Title: cut(markdown.Replace(n.Title), maxTitle), Description: cut(markdown.Replace(n.Text), maxText), Color: colors[n.Tone], Timestamp: n.At.UTC().Format(time.RFC3339)})
	}
	return m
}

// Send publie des messages et traduit la réponse de Discord.
func Send(ctx context.Context, c *http.Client, p core.Post) core.Posted {
	part := webhook.FindStringSubmatch(p.Webhook)
	if part == nil {
		return core.Posted{Problem: "Cette adresse n'est pas celle d'un webhook Discord.", Final: true}
	}
	if len(p.Notices) == 0 || len(p.Notices) > MaxNotices {
		return core.Posted{Problem: "Nombre de messages refusé.", Final: true}
	}
	data, err := json.Marshal(build(p.Notices))
	if err != nil {
		return core.Posted{Problem: "Message illisible.", Final: true}
	}
	address := fmt.Sprintf("%s/api/v10/webhooks/%s/%s?wait=true", endpoint, part[1], part[2])
	if part[3] != "" {
		address += "&thread_id=" + part[3]
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(data))
	if err != nil {
		return core.Posted{Problem: "Adresse illisible.", Final: true}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Nexora (https://github.com/LeoMa33/nexora, 1)")
	res, err := c.Do(req)
	if err != nil {
		// Le texte de l'erreur contient l'adresse, donc le secret du webhook.
		why := "Discord est injoignable depuis le serveur."
		if errors.Is(err, context.DeadlineExceeded) {
			why = "Discord n'a pas répondu à temps."
		}
		return core.Posted{Problem: why}
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode < 300:
		return core.Posted{}
	case res.StatusCode == http.StatusTooManyRequests:
		var slow struct {
			After float64 `json:"retry_after"`
		}
		_ = json.Unmarshal(body, &slow)
		return core.Posted{Problem: "Discord demande de ralentir.", Wait: int(math.Ceil(min(max(slow.After, 1), 3600)))}
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return core.Posted{Problem: "Discord ne connaît pas ce webhook. Il a peut-être été supprimé.", Final: true}
	case res.StatusCode < 500:
		return core.Posted{Problem: fmt.Sprintf("Discord a refusé le message (code %d).", res.StatusCode), Final: true}
	}
	return core.Posted{Problem: fmt.Sprintf("Discord est en panne (code %d).", res.StatusCode)}
}

// Serve lit une demande et écrit la réponse. Il tourne dans un conteneur à
// part : ni le serveur ni l'agent de Nexora n'ont accès à Internet.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var p core.Post
	if err := json.NewDecoder(in).Decode(&p); err != nil {
		return errors.New("demande illisible")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return json.NewEncoder(out).Encode(Send(ctx, c, p))
}
