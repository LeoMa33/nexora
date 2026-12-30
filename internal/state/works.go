package state

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Le temps de voir qu'un changement a réussi.
	workShown = 8 * time.Second
	workMax   = 20
)

// begin montre un changement en cours à tous les écrans. La fonction renvoyée
// en donne l'issue : une réussite s'efface seule, un échec reste avec sa raison
// jusqu'à ce qu'on le ferme.
func (s *Store) begin(t core.Track, services []string) func(core.NetworkChange, error) {
	if t.ID == "" {
		return func(core.NetworkChange, error) {}
	}
	names := map[string]string{}
	for _, x := range s.View().Services {
		names[x.ID] = x.Name
	}
	w := core.LinkWork{Track: t, State: core.WorkRunning, Services: services, Since: time.Now()}
	s.works(func(list []core.LinkWork) []core.LinkWork {
		// Un nouvel essai remplace l'issue précédente du même lien.
		list = slices.DeleteFunc(list, func(x core.LinkWork) bool {
			same := x.From == t.From && x.To == t.To && (t.From != "" || x.Name == t.Name)
			return x.ID == t.ID || x.State != core.WorkRunning && same
		})
		list = append(list, w)
		return list[max(0, len(list)-workMax):]
	})
	return func(out core.NetworkChange, err error) {
		w.State, w.Problem = outcome(out, err, names)
		// Le lien doit être à jour sur la carte au moment où l'on annonce la fin.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.collectReports(ctx)
		s.collectCluster(ctx)
		s.works(func(list []core.LinkWork) []core.LinkWork {
			if i := slices.IndexFunc(list, func(x core.LinkWork) bool { return x.ID == w.ID }); i >= 0 {
				list[i] = w
			}
			return list
		})
		if w.State == core.WorkDone {
			time.AfterFunc(workShown, func() { s.Dismiss(w.ID) })
		}
	}
}

// outcome résume ce qui a été vérifié après coup.
func outcome(out core.NetworkChange, err error, names map[string]string) (core.WorkState, string) {
	if err != nil {
		return core.WorkFailed, err.Error()
	}
	lines := []string{}
	for _, f := range out.Failed {
		lines = append(lines, names[f.Service]+" : "+f.Reason)
	}
	if len(lines) > 0 {
		return core.WorkFailed, "Le changement n'est fait qu'en partie. " + strings.Join(lines, " ")
	}
	for _, id := range out.Pending {
		lines = append(lines, names[id])
	}
	if len(lines) > 0 {
		return core.WorkFailed, "Swarm relance encore " + strings.Join(lines, ", ") + " après plus d'une minute. Le changement n'est pas confirmé : suivez l'état du service dans sa fiche."
	}
	return core.WorkDone, ""
}

// Dismiss oublie un changement terminé.
func (s *Store) Dismiss(id string) {
	s.works(func(list []core.LinkWork) []core.LinkWork {
		return slices.DeleteFunc(list, func(x core.LinkWork) bool { return x.ID == id && x.State != core.WorkRunning })
	})
}

// works change la liste des changements et prévient les écrans ouverts.
func (s *Store) works(change func([]core.LinkWork) []core.LinkWork) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.view.Works = change(slices.Clone(s.view.Works))
	if s.view.Works == nil {
		s.view.Works = []core.LinkWork{}
	}
	s.show()
}

// show envoie la vue aux écrans si elle a changé. Appelé avec mu verrouillé.
func (s *Store) show() {
	// Comparer sans la date : un état identique ne réveille pas les écrans.
	v := s.view
	v.SeenAt = time.Time{}
	same, _ := json.Marshal(v)
	if bytes.Equal(same, s.lastView) {
		return
	}
	s.lastView = same
	if data, err := json.Marshal(s.view); err == nil {
		s.publish(Event{"view", data})
	}
}
