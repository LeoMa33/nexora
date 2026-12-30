package pulse

import (
	"context"
	"testing"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
)

type infra struct {
	online  bool
	problem string
	calls   []string
}

func (i *infra) View() state.View { return state.View{Ready: true, Online: i.online} }
func (i *infra) Beat(_ context.Context, b core.Beat) (core.Beaten, error) {
	i.calls = append(i.calls, b.Address)
	return core.Beaten{Problem: i.problem}, nil
}

func TestPulse(t *testing.T) {
	for _, bad := range []string{"http://signal.exemple.fr/x", "https://localhost/x", "https://192.168.1.4/x", "https://moi@signal.exemple.fr", "rien"} {
		if _, err := Check(bad); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seal, _ := auth.NewSealer(make([]byte, 32))
	in := &infra{online: true, problem: "non"}
	k := &Keeper{Store: st, Seal: seal, Infra: in}
	const address = "https://signal.exemple.fr/abc"
	if k.turn(t.Context()); len(in.calls) != 0 {
		t.Error("un signal est parti sans réglage")
	}
	if k.Set(t.Context(), address) == nil {
		t.Error("une adresse qui ne répond pas est enregistrée")
	}
	if in.problem = ""; k.Set(t.Context(), address) != nil {
		t.Error("adresse refusée")
	}
	if r, err := k.Report(t.Context()); err != nil || r.Host != "signal.exemple.fr" || r.SentAt == nil {
		t.Errorf("%+v, %v", r, err)
	}
	k.turn(t.Context())
	in.online = false
	k.turn(t.Context())
	if len(in.calls) != 3 || in.calls[2] != address {
		t.Errorf("Docker muet, le signal doit cesser : %v", in.calls)
	}
	if err := k.Drop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r, _ := k.Report(t.Context()); r != (Pulse{}) {
		t.Errorf("%+v", r)
	}
}
