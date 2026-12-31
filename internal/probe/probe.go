package probe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	beat   = 2 * time.Second
	search = 5 * time.Second
)

// Run mesure tous les conteneurs du serveur et écrit un résumé par battement,
// une ligne de JSON chacun. Les services y portent leur référence, « docker:… »
// ou « pod:… » : l'agent la traduit.
func Run(ctx context.Context, out io.Writer) error {
	if inode("self") == 0 {
		return errors.New("les réseaux du serveur sont illisibles")
	}
	var (
		j      = newJoiner()
		mu     sync.Mutex
		counts []map[tallyKey]*tally
		lost   int
		spaces = map[uint64]space{}
		stops  = map[uint64]context.CancelFunc{}
		wg     sync.WaitGroup
	)
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	look := func() {
		seen := discover()
		mu.Lock()
		defer mu.Unlock()
		for id, stop := range stops {
			if _, still := seen[id]; !still {
				stop()
				delete(stops, id)
				delete(spaces, id)
			}
		}
		for id, f := range seen {
			var file *os.File
			var addrs []netip.Addr
			err := enter(f.pid, func() (err error) {
				addrs = addresses()
				if stops[id] == nil {
					file, err = tap()
				}
				return err
			})
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) { // arrêté entre-temps
					warn("mesurer un conteneur", err)
				}
				continue
			}
			spaces[id] = space{f.ref, addrs, f.relay}
			if file == nil {
				continue
			}
			life, stop := context.WithCancel(ctx)
			stops[id] = stop
			w := newWatcher(id, j)
			wg.Go(func() {
				err := listen(life, file, beat/2, w.take, func(now time.Time, drops int) {
					m := w.flush(now)
					mu.Lock()
					defer mu.Unlock()
					lost += drops
					if len(m) > 0 {
						counts = append(counts, m)
					}
				})
				if err != nil {
					warn("mesurer un conteneur", err)
					mu.Lock()
					defer mu.Unlock()
					if life.Err() == nil { // à reprendre à la prochaine recherche
						delete(stops, id)
					}
				}
			})
		}
		j.know(maps.Clone(spaces), addresses())
	}
	look()

	enc := json.NewEncoder(out)
	tick, find := time.NewTicker(beat), time.NewTicker(search)
	defer tick.Stop()
	defer find.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-find.C:
			look()
		case now := <-tick.C:
			mu.Lock()
			batch, drops := counts, lost
			counts, lost = nil, 0
			mu.Unlock()
			t := core.Traffic{At: now, Seconds: now.Sub(last).Seconds(), Lost: drops}
			t.Flows, t.Requests, t.Kept = j.report(now, batch)
			last = now
			if err := enc.Encode(t); err != nil {
				return err
			}
		}
	}
}
