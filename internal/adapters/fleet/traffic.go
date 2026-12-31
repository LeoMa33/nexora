package fleet

import (
	"context"
	"slices"
	"strings"

	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/core"
)

// Traffic traduit aussi les pods, puis retire ce qui n'est pas à un service.
func (f *Fleet) Traffic(ctx context.Context, emit func(core.Traffic) error) error {
	return f.Reader.Traffic(ctx, func(t core.Traffic) error {
		swarm.Rename(&t, func(ref string) string {
			if uid, ok := strings.CutPrefix(ref, "pod:"); ok {
				if id := f.kube.PodOwner(uid); id != "" {
					return id
				}
			}
			return ref
		})
		foreign := func(from, to string) bool {
			return strings.Contains(from, ":") || strings.Contains(to, ":") || from == to
		}
		t.Flows = slices.DeleteFunc(t.Flows, func(x core.Flow) bool { return foreign(x.From, x.To) })
		t.Requests = slices.DeleteFunc(t.Requests, func(x core.Request) bool { return foreign(x.From, x.To) })
		return emit(t)
	})
}
