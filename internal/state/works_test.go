package state

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestWorks(t *testing.T) {
	s := New(func(context.Context) ([]string, error) { return nil, nil }, nil)
	s.view.Services = []core.Service{{ID: "a", Name: "web"}, {ID: "b", Name: "db"}}
	events, stop := s.Subscribe()
	defer stop()
	<-events
	<-events
	<-events

	link := core.Track{ID: "premier-essai", Kind: "link", From: "a", To: "b", Name: "web_db"}
	finish := s.begin(link, []string{"a", "b"})
	if w := s.View().Works; len(w) != 1 || w[0].State != core.WorkRunning {
		t.Fatalf("le changement en cours manque : %+v", w)
	}
	if e := <-events; !strings.Contains(string(e.Data), `"running"`) {
		t.Fatalf("les écrans ne sont pas prévenus : %s", e.Data)
	}
	s.Dismiss(link.ID)
	if len(s.View().Works) != 1 {
		t.Fatal("un changement en cours ne se ferme pas")
	}

	finish(core.NetworkChange{}, errors.New("refus"))
	if w := s.View().Works; len(w) != 1 || w[0].State != core.WorkFailed || w[0].Problem != "refus" {
		t.Fatalf("l'échec doit rester avec sa raison : %+v", w)
	}

	// Un nouvel essai du même lien remplace l'échec.
	link.ID = "second-essai"
	finish = s.begin(link, nil)
	if w := s.View().Works; len(w) != 1 || w[0].ID != "second-essai" {
		t.Fatalf("l'ancien échec est resté : %+v", w)
	}
	finish(core.NetworkChange{Failed: []core.ServiceFault{{Service: "b", Reason: "port pris."}}}, nil)
	if w := s.View().Works; w[0].State != core.WorkFailed || !strings.Contains(w[0].Problem, "db : port pris.") {
		t.Fatalf("un échec partiel doit nommer le service : %+v", w)
	}
	s.Dismiss(link.ID)
	if len(s.View().Works) != 0 {
		t.Fatal("l'avis doit se fermer")
	}

	if state, why := outcome(core.NetworkChange{Pending: []string{"a"}}, nil, map[string]string{"a": "web"}); state != core.WorkFailed || !strings.Contains(why, "web") {
		t.Errorf("un service encore relancé n'est pas une réussite : %s %s", state, why)
	}
	if state, _ := outcome(core.NetworkChange{Done: []string{"a"}}, nil, nil); state != core.WorkDone {
		t.Error("réussite attendue")
	}
}
