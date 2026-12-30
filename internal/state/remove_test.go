package state

import (
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestDroppable(t *testing.T) {
	mount := func(names ...string) (out []core.Mount) {
		for _, n := range names {
			out = append(out, core.Mount{Type: "volume", Source: n})
		}
		return out
	}
	services := []core.Service{{ID: "a", Name: "web", Mounts: mount("seul", "commun")}, {ID: "b", Name: "db", Mounts: mount("commun", "autre")}}
	for name, ok := range map[string]bool{"seul": true, "commun": false, "autre": false, "inconnu": false} {
		if err := droppable(services, "a", []string{name}); (err == nil) != ok {
			t.Errorf("%s : %v", name, err)
		}
	}
}
