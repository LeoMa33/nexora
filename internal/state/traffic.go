package state

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/traffic"
)

// Traffic rend les dernières requêtes et le débit des liens.
func (s *Store) Traffic() *traffic.Book { return s.book }

func (s *Store) Sensor(ctx context.Context, node string) (core.Sensor, error) {
	p, err := s.on(node)
	if err != nil {
		return core.Sensor{}, err
	}
	return p.Sensor(ctx)
}

func (s *Store) TurnSensor(ctx context.Context, node string, on bool) error {
	p, err := s.on(node)
	if err != nil {
		return err
	}
	if err := p.TurnSensor(ctx, on); err != nil {
		return err
	}
	if !on {
		s.book.Clear()
		s.showTraffic()
		s.refreshSoon()
	}
	select {
	case s.observe <- struct{}{}:
	default:
	}
	return nil
}

// watchTraffic suit la mesure d'un serveur, tant qu'elle est activée.
func (s *Store) watchTraffic(ctx context.Context, p *peer) {
	for ctx.Err() == nil {
		err := p.Traffic(ctx, func(t core.Traffic) error {
			now := time.Now()
			known := map[string]bool{"": true}
			for _, x := range s.View().All() {
				known[x.ID] = true
			}
			t.Flows = slices.DeleteFunc(t.Flows, func(f core.Flow) bool { return !known[f.From] || !known[f.To] })
			t.Requests = slices.DeleteFunc(t.Requests, func(r core.Request) bool { return !known[r.From] || !known[r.To] })
			if s.book.Add(t, now) {
				s.refreshSoon()
			}
			s.showTraffic()
			return nil
		})
		if err != nil && ctx.Err() == nil {
			slog.Warn("suivi du trafic interrompu", "agent", p.addr, "erreur", err)
		}
		select {
		case <-ctx.Done():
		case <-s.observe:
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Store) showTraffic() {
	data, err := json.Marshal(s.book.Live(time.Now()))
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publish(Event{"traffic", data})
}

// measured ajoute aux liens déduits des réglages ceux que la mesure a vus.
func measured(links []core.Link, seen map[[2]string]int, services []core.Service) []core.Link {
	if len(seen) == 0 {
		return links
	}
	out := slices.Clone(links)
	for i, l := range out {
		if _, ok := seen[[2]string{l.From, l.To}]; ok {
			out[i].Measured = true
			delete(seen, [2]string{l.From, l.To})
		}
	}
	there := func(id string) bool {
		return slices.ContainsFunc(services, func(x core.Service) bool { return x.ID == id })
	}
	for p, port := range seen {
		// Deux réglages peuvent décrire le même lien : seul un lien absent s'ajoute.
		if there(p[0]) && there(p[1]) && !slices.ContainsFunc(out, func(l core.Link) bool { return l.From == p[0] && l.To == p[1] }) {
			out = append(out, core.Link{From: p[0], To: p[1], Port: port, Entries: []string{}, Measured: true})
		}
	}
	return out
}
