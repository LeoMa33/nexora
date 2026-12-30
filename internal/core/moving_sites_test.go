package core

import "testing"

func TestLost(t *testing.T) {
	for _, c := range []struct {
		before, after int
		want          bool
	}{{200, 200, false}, {200, 502, true}, {301, 0, true}, {502, 502, false}, {0, 0, false}, {200, -1, false}, {200, 500, false}} {
		if got := (MovedSite{Before: c.before, After: c.after}).Lost(); got != c.want {
			t.Errorf("%d puis %d : %v", c.before, c.after, got)
		}
	}
}
