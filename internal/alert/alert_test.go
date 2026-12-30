package alert

import (
	"strings"
	"testing"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

func TestIncidents(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	mem := memory{Open: map[string]incident{}}
	plan := Choice{Service: true, Update: true, Server: true, Disk: true, Delay: 2}
	view := state.View{Ready: true, Online: true, Nodes: []core.Node{{ID: "n", Name: "vps", Ready: true}}, Services: []core.Service{{ID: "a", Name: "web", State: core.StateOK}}}
	use := func(part int64) state.Metrics {
		return state.Metrics{Nodes: map[string]core.HostUsage{"n": {DiskUsed: part, DiskTotal: 100}}}
	}
	metrics := use(10)
	// at rejoue l'état actuel à une minute donnée et rend les nouveaux messages.
	at := func(minute float64) string {
		now := start.Add(time.Duration(minute * float64(time.Minute)))
		metrics.At = now
		found, alive := look(view, metrics, mem.Open, now)
		mem.step(plan, found, alive, now)
		titles := []string{}
		for _, n := range mem.Queue {
			titles = append(titles, n.Title)
		}
		mem.Queue = nil
		return strings.Join(titles, " | ")
	}
	want := func(minute float64, title string) {
		t.Helper()
		if got := at(minute); got != title {
			t.Errorf("minute %v : %q, attendu %q", minute, got, title)
		}
	}
	set := func(s core.ServiceState) { view.Services[0].State = s }

	want(0, "")
	set(core.StateDown)
	want(1, "")
	set(core.StateOK) // une coupure brève ne dérange personne
	want(2, "")
	set(core.StateDown)
	want(3, "")
	want(5, "web est en panne")
	want(6, "")
	set(core.StateDegraded) // toujours le même incident
	want(7, "")
	view.Online = false // Nexora ne voit plus rien : ne pas annoncer un retour
	want(8, "")
	want(10, "Nexora n'arrive plus à lire Docker")
	view.Online = true
	want(11, "")
	set(core.StateOK)
	want(12, "Nexora lit de nouveau Docker")
	want(12.5, "")
	want(13.5, "web fonctionne de nouveau")

	view.Services[0].Undone = true
	want(14, "Mise à jour de web annulée")
	want(15, "")
	view.Services[0].Undone = false
	want(16, "")
	want(18, "")

	metrics = use(91)
	want(20, "")
	want(22, "Disque de vps rempli à 91 %")
	metrics = use(88) // pas encore assez de place
	want(23, "")
	want(26, "")
	metrics = use(50)
	want(27, "")
	want(28, "Le disque de vps a de nouveau de la place")

	set(core.StateDown)
	want(30, "")
	want(32, "web est en panne")
	services := view.Services
	view.Services = nil // absent le temps que l'agent réponde
	want(33, "")
	want(35, "")
	view.Services = services
	want(36, "")
	want(39, "")
	view.Services = nil // supprimé
	want(40, "")
	want(51, "")
	if len(mem.Open) != 0 {
		t.Error(mem.Open)
	}
}

func TestBackup(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seal, err := auth.NewSealer(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	k := &Keeper{Store: st, Seal: seal}
	k.Backup(t.Context(), "Sauvegarde en échec", "", false)
	if len(k.mem.Queue) != 0 {
		t.Error("sans webhook, rien ne doit s'accumuler")
	}
	if err := st.SaveSetting(t.Context(), db.SaveSettingParams{Name: keyWebhook, Value: seal.Seal([]byte("https://discord.com/api/webhooks/1/x"), keyWebhook)}); err != nil {
		t.Fatal(err)
	}
	k.Backup(t.Context(), "Sauvegarde en échec", "volume illisible", false)
	k.Backup(t.Context(), "Sauvegarde de nuit réussie", "", true) // à la demande seulement
	if len(k.mem.Queue) != 1 || k.mem.Queue[0].Text != "volume illisible" || k.mem.Queue[0].Tone != core.ToneBad {
		t.Errorf("file : %+v", k.mem.Queue)
	}
}
