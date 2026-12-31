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

func TestRhythm(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		every           int
		now, last, next time.Time
	}{
		{6, at(30, 10), at(30, 9), at(30, 15)},
		{6, at(30, 1), at(29, 21), at(30, 3)},
		{12, at(30, 15), at(30, 15), at(31, 3)},
		{168, at(30, 10), at(27, 3), at(34, 3)},
		{168, at(27, 1), at(20, 3), at(27, 3)},
	} {
		if last, next := (Plan{Hour: 3, Zone: "UTC", Every: c.every}).around(c.now); !last.Equal(c.last) || !next.Equal(c.next) {
			t.Errorf("toutes les %d h, à %v : %v puis %v", c.every, c.now, last, next)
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
