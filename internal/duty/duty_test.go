package duty

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/flaws"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
)

type infra struct {
	view  state.View
	plan  core.Sweep
	err   error
	asked []core.SweepOrder
}

func (i *infra) View() state.View { return i.view }
func (i *infra) SweepRegistry(_ context.Context, _ string, o core.SweepOrder) (core.Sweep, error) {
	i.asked = append(i.asked, o)
	return i.plan, i.err
}

func (i *infra) Waste(context.Context, string) (core.Waste, error) { return core.Waste{}, nil }
func (i *infra) Clean(context.Context, string, core.CleanOrder) (core.Cleaned, error) {
	return core.Cleaned{}, nil
}

func TestSpare(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	got := spare([]core.WasteImage{
		{ID: "vieille", Tags: []string{"nginx:1.26"}, Created: day(1)},
		{ID: "recente", Tags: []string{"nginx:1.27"}, Created: day(2)},
		{ID: "maison", Tags: []string{"site:1"}, Created: day(1), Local: true},
		{ID: "ailleurs", Tags: []string{"localhost:5000/outil:2"}, Created: day(3)},
		{ID: "ailleurs-1", Tags: []string{"localhost:5000/outil"}, Created: day(2)},
		{ID: "anonyme", Tags: []string{}, Created: day(4)},
	})
	if want := []string{"anonyme", "ailleurs-1", "vieille"}; !slices.Equal(got, want) {
		t.Errorf("%v au lieu de %v", got, want)
	}
}

func TestSweep(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in := &infra{view: state.View{Ready: true, Online: true, Services: []core.Service{{ID: "r", Name: "registre", Image: "registry:3"}}}, plan: core.Sweep{Blobs: 2, Bytes: 50_000_000}}
	alerts := []string{}
	k := &Keeper{Store: st, Infra: in, Record: func(context.Context, string, string) {},
		Alert: func(_ context.Context, title, text string, _ bool) { alerts = append(alerts, title+" : "+text) }}
	last := func() Passed {
		t.Helper()
		list, err := k.List(t.Context())
		if err != nil || list[1].Last == nil {
			t.Fatalf("%+v, %v", list, err)
		}
		return *list[1].Last
	}
	if list, err := k.List(t.Context()); err != nil || slices.ContainsFunc(list, func(d Duty) bool { return d.Plan.On }) {
		t.Fatalf("rien ne doit être actif au départ : %+v, %v", list, err)
	}
	k.due(t.Context(), time.Now().Add(60*24*time.Hour))
	if len(in.asked) > 0 {
		t.Error("un travail inactif est parti")
	}
	if k.Set(t.Context(), Sweep, Chore{On: true, Schedule: "0 4 1 * *", Zone: "UTC", Service: "autre"}) == nil {
		t.Error("registre inconnu accepté")
	}
	if err := k.Set(t.Context(), Sweep, Chore{On: true, Schedule: "* * * * *", Zone: "UTC", Service: "registre"}); err != nil {
		t.Fatal(err)
	}
	k.due(t.Context(), time.Now())
	if len(in.asked) > 0 {
		t.Error("parti avant l'heure")
	}
	k.due(t.Context(), time.Now().Add(time.Minute))
	if len(in.asked) != 2 || in.asked[0].Apply || !in.asked[1].Apply || last().Text != "registre, 50 Mo libérés" || !last().Good {
		t.Errorf("%+v %+v", in.asked, last())
	}
	in.plan, in.asked = core.Sweep{}, nil
	k.do(t.Context(), Sweep)
	if len(in.asked) != 1 || last().Text != "registre, rien à libérer" {
		t.Errorf("sans rien à rendre, le registre ne doit pas s'arrêter : %+v", in.asked)
	}
	in.err = core.Refusal("Le disque est plein.")
	k.do(t.Context(), Sweep)
	if last().Good || len(alerts) != 1 || !strings.Contains(alerts[0], "Le disque est plein.") {
		t.Errorf("%+v %v", last(), alerts)
	}
}

func TestVerdict(t *testing.T) {
	flaw := func(id, severity, fixed string) core.Flaw {
		return core.Flaw{ID: id, Severity: severity, Fixed: fixed, Package: "p"}
	}
	old := []flaws.Status{{Image: "a", Result: &core.Scan{Flaws: []core.Flaw{flaw("1", "critical", "2")}}}, {Image: "b"}}
	now := []flaws.Status{
		{Image: "a", Services: []string{"web"}, State: "done", Result: &core.Scan{Critical: 2, Flaws: []core.Flaw{flaw("1", "critical", "2"), flaw("2", "critical", "3"), flaw("3", "critical", ""), flaw("4", "high", "1")}}},
		{Image: "b", Services: []string{"api"}, State: "done", Result: &core.Scan{Critical: 1, Flaws: []core.Flaw{flaw("9", "critical", "2")}}},
	}
	text, warn := verdict(old, now, map[string]bool{"a1p": true})
	if !warn || text != "2 images vérifiées, 1 nouvelle faille critique à corriger dans web" {
		t.Errorf("%q %v", text, warn)
	}
	if text, warn := verdict(now, now, map[string]bool{"a1p": true, "a2p": true, "b9p": true}); warn || text != "2 images vérifiées, aucune nouvelle faille critique à corriger" {
		t.Errorf("%q %v", text, warn)
	}
}
