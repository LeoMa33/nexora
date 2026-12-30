package kube

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

type netSample struct {
	at     time.Time
	rx, tx uint64
}

// stats est la partie utile de ce que chaque serveur dit de ses pods.
type stats struct {
	Pods []struct {
		PodRef struct{ UID string }
		CPU    *struct{ UsageNanoCores uint64 }
		Memory *struct{ WorkingSetBytes uint64 }
		Net    *struct {
			Time             time.Time
			RxBytes, TxBytes uint64
		} `json:"network"`
	}
}

// measure lit la consommation des pods auprès de chaque serveur du cluster.
func (r *Reader) measure(ctx context.Context, s *session) {
	tick := time.NewTicker(usageEvery)
	defer tick.Stop()
	for {
		r.mu.Lock()
		nodes, pods := r.last.Nodes, s.pods
		r.mu.Unlock()
		found := make([]stats, len(nodes))
		var wg sync.WaitGroup
		for i, n := range nodes {
			if !n.Ready {
				continue
			}
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(ctx, usageEvery)
				defer cancel()
				raw, err := s.api.CoreV1().RESTClient().Get().Resource("nodes").Name(n.Name).SubResource("proxy").Suffix("stats/summary").DoRaw(ctx)
				if err == nil {
					_ = json.Unmarshal(raw, &found[i])
				}
			})
		}
		wg.Wait()
		usage, seen := map[string]core.Usage{}, map[string]netSample{}
		for i, st := range found {
			for _, p := range st.Pods {
				id := pods[p.PodRef.UID]
				if id == "" {
					continue
				}
				var u core.Usage
				if p.CPU != nil && nodes[i].CPUs > 0 {
					u.CPU = float64(p.CPU.UsageNanoCores) / 1e9 / float64(nodes[i].CPUs) * 100
				}
				if p.Memory != nil {
					u.Memory = int64(p.Memory.WorkingSetBytes)
				}
				if p.Net != nil {
					now := netSample{p.Net.Time, p.Net.RxBytes, p.Net.TxBytes}
					seen[p.PodRef.UID] = now
					before, ok := s.samples[p.PodRef.UID]
					if dt := now.at.Sub(before.at).Seconds(); ok && dt > 0 && now.rx >= before.rx && now.tx >= before.tx {
						u.RxRate, u.TxRate = float64(now.rx-before.rx)/dt, float64(now.tx-before.tx)/dt
					}
				}
				usage[id] = usage[id].Add(u)
			}
		}
		s.samples = seen
		r.mu.Lock()
		if ctx.Err() == nil {
			r.usage = usage
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
