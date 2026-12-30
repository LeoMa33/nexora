package cron

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	from := time.Date(2026, 12, 30, 22, 7, 30, 0, paris) // un mercredi
	for text, want := range map[string]string{
		"*/5 * * * *":     "2026-12-30 22:10",
		"0 * * * *":       "2026-12-30 23:00",
		"30 3 * * *":      "2026-12-31 03:30",
		"0 8 * * 1":       "2027-01-04 08:00",
		"0 4 1 * *":       "2027-01-01 04:00",
		"0 0 29 2 *":      "2028-02-29 00:00",
		"15 9-17/4 * * 7": "2027-01-03 09:15",
		"0 0 13 * 5":      "2027-01-01 00:00", // un 13 ou un vendredi, comme cron
		"0 0 31 2 *":      "0001-01-01 00:00",
	} {
		s, err := Parse(text)
		if err != nil {
			t.Errorf("%s : %v", text, err)
			continue
		}
		if got := s.Next(from).Format("2006-01-02 15:04"); got != want {
			t.Errorf("%s : %s, attendu %s", text, got, want)
		}
	}
	for _, text := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "a * * * *", "5-1 * * * *", "*/0 * * * *", "* * 0 * *"} {
		if _, err := Parse(text); err == nil {
			t.Errorf("« %s » accepté", text)
		}
	}
}
