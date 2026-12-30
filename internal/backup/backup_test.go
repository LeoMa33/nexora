package backup

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
)

func TestAround(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	p := Plan{Hour: 3, Zone: "Europe/Paris"}
	for _, c := range []struct{ now, last, next time.Time }{
		{time.Date(2026, 7, 2, 1, 0, 0, 0, paris), time.Date(2026, 7, 1, 3, 0, 0, 0, paris), time.Date(2026, 7, 2, 3, 0, 0, 0, paris)},
		{time.Date(2026, 7, 2, 3, 0, 0, 0, paris), time.Date(2026, 7, 2, 3, 0, 0, 0, paris), time.Date(2026, 7, 3, 3, 0, 0, 0, paris)},
		// La nuit du changement d'heure garde la même heure locale.
		{time.Date(2026, 10, 25, 12, 0, 0, 0, paris), time.Date(2026, 10, 25, 3, 0, 0, 0, paris), time.Date(2026, 10, 26, 3, 0, 0, 0, paris)},
	} {
		last, next := p.around(c.now.UTC())
		if !last.Equal(c.last) || !next.Equal(c.next) {
			t.Errorf("%v : %v puis %v", c.now, last, next)
		}
	}
}

func TestChosen(t *testing.T) {
	v := state.View{}
	for _, x := range []core.Volume{
		{Name: "base", Driver: "local"}, {Name: "ignore", Driver: "local"}, {Name: "distant", Driver: "nfs"},
		{Name: "nexora_donnees", Driver: "local"}, {Name: strings.Repeat("a", 64), Driver: "local"},
	} {
		x.NodeID = "n"
		v.Volumes = append(v.Volumes, x)
	}
	got := Plan{Skip: []Target{{"n", "ignore"}}}.chosen(v)
	if !slices.Equal(got, []Target{{"n", "base"}}) {
		t.Error(got)
	}
}
