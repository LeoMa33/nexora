package api

import (
	"encoding/base64"
	"testing"

	"github.com/LeoMa33/nexora/internal/store"
)

func TestLogos(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &Logos{Store: st.Queries}
	image := png + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nreste"))
	for _, step := range []struct {
		name, image string
		want        int
	}{{"a_site", image, 1}, {"b", image, 2}, {"a_site", "", 1}, {"inconnu", "", 1}} {
		if err := l.set(t.Context(), step.name, step.image); err != nil {
			t.Fatal(err)
		}
		if list, err := l.all(t.Context()); err != nil || len(list) != step.want {
			t.Fatalf("%s : %v %v", step.name, list, err)
		}
	}
	svg := base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)>"))
	for image, ok := range map[string]bool{image: true, png + svg: false, webp + svg: false, "data:image/svg+xml;base64," + svg: false} {
		if drawn(image) != ok {
			t.Errorf("%.40s : %v attendu", image, ok)
		}
	}
}
