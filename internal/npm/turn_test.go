package npm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

var essais = turns{{Host: "boutique_api", Port: 3000, To: "api.npm.svc.cluster.local", ToPort: 3000}, {Host: "outils_gitea", Port: 443, To: "g.npm.svc.cluster.local", ToPort: 4443}}

func TestRewrite(t *testing.T) {
	for old, want := range map[string]string{
		"proxy_pass       http://boutique_api:3000/v1;":       "proxy_pass       http://api.npm.svc.cluster.local:3000/v1;",
		"proxy_pass https://outils_gitea;":                    "proxy_pass https://g.npm.svc.cluster.local:4443;",
		"proxy_pass http://outils_gitea;":                     "",
		"proxy_pass http://boutique_api:30001;":               "",
		"proxy_pass http://ma-boutique_api:3000;":             "",
		"upstream x {\n  server boutique_api:3000 weight=2;}": "upstream x {\n  server api.npm.svc.cluster.local:3000 weight=2;}",
		"server {\n  server_name boutique_api;\n}":            "",
		"proxy_pass $forward_scheme://$server:$port;":         "",
	} {
		if want == "" {
			want = old
		}
		if got := essais.rewrite(old); got != want {
			t.Errorf("%q devient %q", old, got)
		}
	}
}

func TestRetarget(t *testing.T) {
	sent := map[string]map[string]any{}
	var wrote map[string]string
	a := API{Run: func(_ context.Context, script string, line []byte) ([]byte, error) {
		switch script {
		case readFiles:
			return []byte(`{"/data/nginx/stream/1.conf":"proxy_pass boutique_api:3000;","/data/nginx/custom/a.conf":"rien"}`), nil
		case writeFiles:
			_ = json.Unmarshal(line, &wrote)
			return []byte("1"), nil
		}
		var q struct {
			Method, Path string
			Body         map[string]any
		}
		_ = json.Unmarshal(line, &q)
		body := "[]"
		switch {
		case q.Method == "PUT":
			sent[q.Path], body = q.Body, "{}"
		case strings.HasSuffix(q.Path, "proxy-hosts"):
			body = `[{"id":1,"forward_host":"autre","forward_port":80,"advanced_config":"","locations":[{"path":"/api","forward_host":"boutique_api/v1","forward_port":3000}]},{"id":2,"forward_host":"autre","forward_port":3000}]`
		case strings.HasSuffix(q.Path, "streams"):
			body = `[{"id":4,"forwarding_host":"Boutique_api","forwarding_port":3000}]`
		}
		out, _ := json.Marshal(map[string]any{"status": 200, "body": body})
		return out, nil
	}}
	if err := a.Retarget(context.Background(), essais); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || len(wrote) != 1 {
		t.Fatalf("%v %v", sent, wrote)
	}
	place := sent["/nginx/proxy-hosts/1"]["locations"].([]any)[0].(map[string]any)
	if place["forward_host"] != "api.npm.svc.cluster.local/v1" || place["path"] != "/api" {
		t.Errorf("%v", place)
	}
	if sent["/nginx/streams/4"]["forwarding_host"] != essais[0].To {
		t.Errorf("%v", sent)
	}
	var _ core.Turn
}
