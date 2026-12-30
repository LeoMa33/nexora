package discord

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const good = "https://discord.com/api/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz"

func TestValid(t *testing.T) {
	for address, ok := range map[string]bool{
		good: true,
		"https://canary.discord.com/api/v10/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz":          true,
		"https://discordapp.com/api/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz?thread_id=123456": true,
		"http://discord.com/api/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz":                      false,
		"https://discord.com.exemple.fr/api/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz":          false,
		"https://exemple.fr/?u=" + good: false,
		good + "/../../../users/@me":    false,
	} {
		if Valid(address) != ok {
			t.Errorf("%s : %v attendu", address, ok)
		}
	}
}

func TestSend(t *testing.T) {
	var path, body string
	status, answer := 200, "{}"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, body = r.URL.String(), string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	old := endpoint
	endpoint = srv.URL
	defer func() { endpoint = old }()

	p := core.Post{Webhook: good}
	for range MaxNotices {
		p.Notices = append(p.Notices, core.Notice{Title: strings.Repeat("_", 500), Text: strings.Repeat("*", 5000), Tone: core.ToneBad, At: time.Now()})
	}
	if got := Send(t.Context(), srv.Client(), p); got.Problem != "" {
		t.Fatal(got)
	}
	if path != "/api/v10/webhooks/123456789012345678/abcDEF_ghi-jklmnopqrstuvwxyz?wait=true" {
		t.Error(path)
	}
	var m message
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, e := range m.Embeds {
		total += len([]rune(e.Title)) + len([]rune(e.Description))
		if len([]rune(e.Title)) > 256 {
			t.Error("titre trop long")
		}
	}
	if total > 6000 {
		t.Errorf("%d caractères, Discord en accepte 6 000", total)
	}
	if !strings.Contains(body, `"parse":[]`) {
		t.Error("les mentions doivent être interdites")
	}

	status, answer = 429, `{"retry_after": 2.3}`
	if got := Send(t.Context(), srv.Client(), p); got.Wait != 3 || got.Final {
		t.Error(got)
	}
	status = 404
	if got := Send(t.Context(), srv.Client(), p); !got.Final {
		t.Error(got)
	}
	status = 502
	if got := Send(t.Context(), srv.Client(), p); got.Final || got.Problem == "" {
		t.Error(got)
	}
	srv.Close()
	if got := Send(t.Context(), http.DefaultClient, p); got.Problem == "" || strings.Contains(got.Problem, "abcDEF") {
		t.Error("l'adresse ne doit pas apparaître :", got)
	}
}
