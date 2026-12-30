package registry

import (
	"slices"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestMark(t *testing.T) {
	d := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	services := []core.Service{
		{Name: "site", Image: "ghcr.io/moi/app:latest", Digest: d("a"), Previous: "ghcr.io/moi/app:1.0@" + d("b"), Releases: []core.Release{{Image: "ghcr.io/moi/app:latest", Digest: d("a")}, {Image: "ghcr.io/moi/app:latest", Digest: d("c")}}},
		{Name: "autre", Image: "docker.io/moi/app:latest"},
	}
	list := []core.ShelfVersion{
		{ID: "neuve", Digest: d("e"), Tags: []string{"latest"}},
		{ID: "service", Digest: d("a")},
		{ID: "retour", Digest: d("9"), Parts: []string{d("b")}},
		{ID: "ancienne", Digest: d("c")},
		{ID: "libre", Digest: d("f"), Tags: []string{"0.1"}},
	}
	keep := Mark("ghcr.io", "moi/app", services, list)
	for i, want := range []struct{ services, former int }{{1, 0}, {1, 0}, {1, 0}, {0, 1}, {0, 0}} {
		if v := list[i]; len(v.Services) != want.services || len(v.Former) != want.former {
			t.Errorf("%s : %v %v", v.ID, v.Services, v.Former)
		}
	}
	for _, x := range []string{"latest", d("a"), d("b")} {
		if !slices.Contains(keep, x) {
			t.Errorf("%s n'est pas gardée", x)
		}
	}
	if slices.Contains(keep, d("c")) {
		t.Error("une ancienne version est gardée de force")
	}
	if k := Known("ghcr.io", services); !slices.Equal(k, []string{"moi/app"}) {
		t.Errorf("connues : %v", k)
	}
}
