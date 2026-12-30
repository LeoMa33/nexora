package history

import (
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
)

type infra struct {
	view state.View
	m    state.Metrics
}

func (i *infra) View() state.View       { return i.view }
func (i *infra) Metrics() state.Metrics { return i.m }

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestEvents(t *testing.T) {
	start := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	svc := core.Service{ID: "a", Name: "web", Orchestrator: core.KindSwarm, Mode: "replicated", Image: "nginx:1", Desired: 1, State: core.StateOK, UpdatedAt: start}
	in := &infra{view: state.View{Ready: true, Online: true, Nodes: []core.Node{{ID: "n", Name: "vps", Ready: true, Engine: "29.1"}}, Services: []core.Service{svc}}}
	k := &Keeper{Store: open(t), Infra: in}
	told := 0
	at := func(minute int) string {
		t.Helper()
		if err := k.notice(t.Context(), in.view, start.Add(time.Duration(minute)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		list, err := k.Events(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, e := range list[:len(list)-told] {
			out = append(out, e.Name+" : "+e.Text)
		}
		told = len(list)
		return strings.Join(out, " | ")
	}
	want := func(minute int, text string) {
		t.Helper()
		if got := at(minute); got != text {
			t.Errorf("minute %d : %q, attendu %q", minute, got, text)
		}
	}
	s := &in.view.Services[0]
	crash := func(minute int) {
		s.Tasks = append(s.Tasks, core.ServiceTask{State: "failed", Since: start.Add(time.Duration(minute) * time.Minute), Error: "task: non-zero exit (137)"})
	}

	want(0, "") // ce qui existait déjà n'est pas un événement
	s.State = core.StateUpdating
	want(1, "")
	s.State, s.Image = core.StateOK, "nginx:2"
	want(2, "web : Passe de nginx:1 à nginx:2")
	crash(3)
	want(3, "web : Arrêté de force (code 137), souvent faute de mémoire")
	crash(4)
	crash(5)
	want(5, "") // le même incident, compté
	if list, _ := k.Events(t.Context(), "swarm/web"); list[0].Count != 3 {
		t.Errorf("arrêts comptés : %d", list[0].Count)
	}
	s.State, s.Issue = core.StateDown, "No such image"
	want(6, "web : En panne. No such image")

	// Nexora redémarre : il reprend où il en était.
	k = &Keeper{Store: k.Store, Infra: in}
	want(7, "")
	s.State = core.StateOK
	want(16, "web : Fonctionne de nouveau, après 10 minutes")
	s.State, s.UpdatedAt = core.StateUpdating, start.Add(16*time.Minute)
	want(16, "")
	s.State = core.StateOK
	want(16, "web : Relancé, ou réglages changés")
	in.view.Nodes[0].Engine = "29.2"
	want(17, "vps : Docker est passé de 29.1 à 29.2")
	in.view.Online = false
	want(18, "")
	in.view.Online = true
	want(23, "Docker : Docker n'a pas répondu à Nexora pendant 5 minutes")
	in.view.Services = nil
	want(24, "")
	want(27, "web : Supprimé")
	svc.Name = "neuf"
	in.view.Services = []core.Service{svc}
	want(28, "neuf : Créé avec l'image nginx:1")
}

func TestMeasures(t *testing.T) {
	in := &infra{view: state.View{Services: []core.Service{{ID: "a", Name: "web", Orchestrator: core.KindSwarm}}}}
	k := &Keeper{Store: open(t), Infra: in}
	from := time.Now().Truncate(slot).Add(-2 * slot)
	for i := range 6 {
		at := from.Add(time.Duration(i) * slot / 3)
		in.m = state.Metrics{At: at, Nodes: map[string]core.HostUsage{"n": {CPU: float64(i), DiskUsed: 50}}, Services: map[string]core.Usage{"a": {CPU: float64(i), Memory: 100}}}
		if err := k.measure(t.Context(), in.m, at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := k.Trend(t.Context(), "swarm/web", "jour")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Points) != 2 || got.Points[0].CPU != 1 || got.Points[0].CPUMax != 2 || got.Points[1].CPU != 4 || got.Points[1].Memory != 100 {
		t.Errorf("points : %+v", got.Points)
	}
	if got, err := k.Trend(t.Context(), NodeSubject("n"), "mois"); err != nil || len(got.Points) == 0 || got.Points[0].Disk != 50 {
		t.Errorf("mois : %+v, %v", got, err)
	}
	if _, err := k.Trend(t.Context(), "x", "siècle"); err == nil {
		t.Error("durée inconnue acceptée")
	}
}
