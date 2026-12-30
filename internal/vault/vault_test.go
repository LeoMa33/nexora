package vault

import (
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	list, err := parse([]byte(`[
		{"id":"a","time":"2026-01-01T03:00:00Z","tags":["volume=base"],"summary":{"total_bytes_processed":12}},
		{"id":"b","time":"2026-01-02T03:00:00Z","tags":["volume=base","avant-restauration"]},
		{"id":"c","time":"2026-01-03T03:00:00Z","tags":["autre"]}]`))
	if err != nil || len(list) != 2 || list[0].ID != "b" || !list[0].Before || list[1].Size != 12 {
		t.Error(list, err)
	}
}

func TestReason(t *testing.T) {
	for problem, want := range map[string]string{
		`{"message_type":"error","error":{"message":"lchown: operation not permitted"},"item":"/f"}` + "\n" + `{"message_type":"exit_error","message":"Fatal: There were 1 errors"}`: "lchown: operation not permitted /f",
		`{"message_type":"exit_error","message":"Fatal: dépôt absent"}`: "dépôt absent",
		"une ligne\nla dernière": "la dernière",
	} {
		if got := reasonIn(problem); got != want {
			t.Errorf("%q au lieu de %q", got, want)
		}
	}
	if explain(nil, "bruit") != nil || explain(errors.New("x"), "no space left on device").Error() != "le disque du serveur est plein" {
		t.Error("explain")
	}
}
