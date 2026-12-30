package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/LeoMa33/nexora/internal/store"
)

const password = "un mot de passe correct"

type bench struct {
	*Service
	clock  time.Time
	secret string
}

func (b *bench) digits(t *testing.T) string {
	t.Helper()
	d, err := totp.GenerateCode(b.secret, b.clock)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func newBench(t *testing.T) (*bench, string) {
	t.Helper()
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seal, err := NewSealer(randomBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{Service: New(st, seal), clock: time.Unix(1_800_000_000, 0)}
	b.now = func() time.Time { return b.clock }
	enrollment, err := b.StartSetup(t.Context(), b.SetupCode(), password)
	if err != nil {
		t.Fatal(err)
	}
	b.secret = enrollment.Secret
	token, err := b.FinishSetup(t.Context(), b.SetupCode(), b.digits(t), "test")
	if err != nil {
		t.Fatal(err)
	}
	return b, token
}

func status(err error) int {
	var refused *Error
	if errors.As(err, &refused) {
		return refused.Status
	}
	return 0
}

func TestSetupHappensOnce(t *testing.T) {
	b, token := newBench(t)
	if _, ok := b.Session(t.Context(), token); !ok {
		t.Fatal("la création du compte doit ouvrir une session")
	}
	if _, err := b.StartSetup(t.Context(), b.SetupCode(), password); status(err) != 409 {
		t.Fatalf("un second compte doit être refusé, reçu %v", err)
	}
}

func TestCodeWorksOnce(t *testing.T) {
	b, _ := newBench(t)
	b.clock = b.clock.Add(time.Minute)
	d := b.digits(t)
	if _, err := b.Login(t.Context(), password, d, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Login(t.Context(), password, d, ""); status(err) != 401 {
		t.Fatalf("un code déjà utilisé doit être refusé, reçu %v", err)
	}
}

func TestFailuresLock(t *testing.T) {
	b, _ := newBench(t)
	b.clock = b.clock.Add(time.Minute)
	for range freeTries {
		if _, err := b.Login(t.Context(), "faux mot de passe", b.digits(t), ""); status(err) != 401 {
			t.Fatalf("attendu 401, reçu %v", err)
		}
	}
	_, err := b.Login(t.Context(), password, b.digits(t), "")
	if status(err) != 429 || !strings.Contains(err.Error(), "secondes") {
		t.Fatalf("la connexion doit être bloquée un moment, reçu %v", err)
	}
	b.clock = b.clock.Add(time.Hour)
	if _, err := b.Login(t.Context(), password, b.digits(t), ""); err != nil {
		t.Fatalf("le blocage doit prendre fin, reçu %v", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	b, token := newBench(t)
	if _, ok := b.Session(t.Context(), ""); ok {
		t.Fatal("un jeton vide ne doit rien ouvrir")
	}
	b.clock = b.clock.Add(8 * 24 * time.Hour)
	if _, ok := b.Session(t.Context(), token); ok {
		t.Fatal("une session inutilisée depuis 8 jours doit expirer")
	}
}

func TestSensitiveActionsNeedRecentProof(t *testing.T) {
	b, token := newBench(t)
	b.clock = b.clock.Add(time.Hour)
	sess, _ := b.Session(t.Context(), token)
	if err := b.ChangePassword(t.Context(), sess, password+"!"); status(err) != 403 {
		t.Fatalf("attendu une demande de confirmation, reçu %v", err)
	}
	if err := b.Confirm(t.Context(), sess, password, b.digits(t)); err != nil {
		t.Fatal(err)
	}
	sess, _ = b.Session(t.Context(), token)
	if err := b.ChangePassword(t.Context(), sess, password+"!"); err != nil {
		t.Fatal(err)
	}
	b.clock = b.clock.Add(time.Minute)
	if _, err := b.Login(t.Context(), password, b.digits(t), ""); status(err) != 401 {
		t.Fatalf("l'ancien mot de passe doit être refusé, reçu %v", err)
	}
}

func TestSealerBindsPurpose(t *testing.T) {
	s, err := NewSealer(randomBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	box := s.Seal([]byte("secret"), "totp")
	if got, err := s.Open(box, "totp"); err != nil || string(got) != "secret" {
		t.Fatalf("lecture impossible : %q %v", got, err)
	}
	if _, err := s.Open(box, "autre"); err == nil {
		t.Fatal("un contenu ne doit pas pouvoir servir à un autre usage")
	}
}
