// Package cron lit un horaire écrit comme dans cron et dans Kubernetes :
// minute, heure, jour du mois, mois, jour de la semaine.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Schedule struct {
	minute, hour, day, month, week uint64
	// Un « * » dans l'un des deux jours laisse décider l'autre seul.
	anyDay, anyWeek bool
}

func Parse(text string) (Schedule, error) {
	f := strings.Fields(text)
	if len(f) != 5 {
		return Schedule{}, fmt.Errorf("un horaire compte 5 parties, celui-ci en a %d", len(f))
	}
	var s Schedule
	for i, x := range []struct {
		into     *uint64
		min, max int
		name     string
	}{{&s.minute, 0, 59, "minutes"}, {&s.hour, 0, 23, "heures"}, {&s.day, 1, 31, "jours du mois"}, {&s.month, 1, 12, "mois"}, {&s.week, 0, 7, "jours de la semaine"}} {
		v, err := field(f[i], x.min, x.max)
		if err != nil {
			return Schedule{}, fmt.Errorf("%s : %w", x.name, err)
		}
		*x.into = v
	}
	if s.week&(1<<7) != 0 { // 7 est aussi dimanche
		s.week |= 1
	}
	s.anyDay, s.anyWeek = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	return s, nil
}

func field(text string, low, high int) (uint64, error) {
	var out uint64
	for part := range strings.SplitSeq(text, ",") {
		span, pace, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(pace)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("« %s » n'est pas un pas valable", pace)
			}
			step = n
		}
		from, to := low, high
		if span != "*" {
			a, b, ranged := strings.Cut(span, "-")
			n, err := strconv.Atoi(a)
			if err != nil {
				return 0, fmt.Errorf("« %s » n'est pas un nombre", a)
			}
			if from = n; !stepped {
				to = n
			}
			if ranged {
				if to, err = strconv.Atoi(b); err != nil {
					return 0, fmt.Errorf("« %s » n'est pas un nombre", b)
				}
			}
		}
		if from < low || to > high || from > to {
			return 0, fmt.Errorf("« %s » sort de %d à %d", part, low, high)
		}
		for v := from; v <= to; v += step {
			out |= 1 << v
		}
	}
	return out, nil
}

func (s Schedule) on(t time.Time) bool {
	if s.month&(1<<int(t.Month())) == 0 {
		return false
	}
	day, week := s.day&(1<<t.Day()) != 0, s.week&(1<<int(t.Weekday())) != 0
	if s.anyDay || s.anyWeek {
		return day && week
	}
	return day || week
}

// Next donne le premier passage après t, dans le fuseau de t. La valeur est
// nulle si l'horaire n'arrive jamais, comme un 31 février.
func (s Schedule) Next(t time.Time) time.Time {
	zone := t.Location()
	for d := range 366 * 5 {
		day := time.Date(t.Year(), t.Month(), t.Day()+d, 12, 0, 0, 0, zone)
		if !s.on(day) {
			continue
		}
		for h := range 24 {
			if s.hour&(1<<h) == 0 {
				continue
			}
			for m := range 60 {
				if s.minute&(1<<m) == 0 {
					continue
				}
				at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, zone)
				if at.After(t) {
					return at
				}
			}
		}
	}
	return time.Time{}
}
