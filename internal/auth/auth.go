// Package auth protège l'accès à Nexora : un seul compte, avec passkey ou mot
// de passe et code à usage unique.
package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp/totp"

	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	idleLimit   = 7 * 24 * time.Hour
	totalLimit  = 30 * 24 * time.Hour
	freshLimit  = 10 * time.Minute
	pendingLife = 10 * time.Minute
	minPassword = 12
	maxPassword = 256
	totpPeriod  = 30
	freeTries   = 5
	maxLock     = 15 * time.Minute
)

// Error est un refus à montrer tel quel à la personne.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func refuse(status int, msg string) error { return &Error{status, msg} }

type Service struct {
	store *store.Store
	seal  *Sealer
	now   func() time.Time

	mu        sync.Mutex
	setupCode string
	pending   *pendingSetup
	ceremony  map[string]ceremony
	failures  int
	lockedTo  time.Time
}

type pendingSetup struct {
	password string // haché
	secret   string
	until    time.Time
}

type ceremony struct {
	data  webauthn.SessionData
	until time.Time
}

func New(st *store.Store, seal *Sealer) *Service {
	return &Service{store: st, seal: seal, now: time.Now, setupCode: newSetupCode(), ceremony: map[string]ceremony{}}
}

// SetupCode est demandé à la création du compte. Il n'est visible que dans les
// logs du serveur, donc seulement par qui administre déjà la machine.
func (s *Service) SetupCode() string { return s.setupCode }

func (s *Service) HasAccount(ctx context.Context) (bool, error) {
	_, err := s.store.GetAccount(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) account(ctx context.Context) (db.Account, error) {
	a, err := s.store.GetAccount(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return a, refuse(http.StatusConflict, "Le compte n'est pas encore créé.")
	}
	return a, err
}

// Enrollment est montré une seule fois, pendant la création du compte.
type Enrollment struct {
	Secret string `json:"secret"`
	QR     string `json:"qr"`
}

func (s *Service) StartSetup(ctx context.Context, code, password string) (Enrollment, error) {
	if err := s.checkSetup(ctx, code); err != nil {
		return Enrollment{}, err
	}
	if err := validPassword(password); err != nil {
		return Enrollment{}, err
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Nexora", AccountName: "proprietaire", Period: totpPeriod})
	if err != nil {
		return Enrollment{}, err
	}
	img, err := key.Image(240, 240)
	if err != nil {
		return Enrollment{}, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return Enrollment{}, err
	}
	hash := hashPassword(password)
	s.mu.Lock()
	s.pending = &pendingSetup{hash, key.Secret(), s.now().Add(pendingLife)}
	s.mu.Unlock()
	return Enrollment{Secret: key.Secret(), QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
}

func (s *Service) FinishSetup(ctx context.Context, code, digits, agent string) (string, error) {
	if err := s.checkSetup(ctx, code); err != nil {
		return "", err
	}
	s.mu.Lock()
	p := s.pending
	s.mu.Unlock()
	if p == nil || s.now().After(p.until) {
		return "", refuse(http.StatusConflict, "La création du compte a expiré. Recommencez depuis le début.")
	}
	step, ok := s.matchTOTP(digits, p.secret)
	if !ok {
		s.fail()
		return "", refuse(http.StatusUnauthorized, "Ce code ne correspond pas. Vérifiez l'heure de votre téléphone.")
	}
	err := s.store.CreateAccount(ctx, db.CreateAccountParams{
		Handle: randomBytes(32), PasswordHash: p.password, TotpSealed: s.seal.Seal([]byte(p.secret), "totp"),
		TotpStep: step, CreatedAt: s.now().Unix(),
	})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.pending = nil
	s.mu.Unlock()
	s.succeed()
	s.journal(ctx, "Compte créé", agent)
	return s.open(ctx, "mot de passe et code", agent)
}

func (s *Service) checkSetup(ctx context.Context, code string) error {
	if err := s.locked(); err != nil {
		return err
	}
	exists, err := s.HasAccount(ctx)
	if err != nil {
		return err
	}
	if exists {
		return refuse(http.StatusConflict, "Le compte existe déjà.")
	}
	clean := strings.ToUpper(strings.TrimSpace(code))
	if subtle.ConstantTimeCompare([]byte(clean), []byte(s.setupCode)) != 1 {
		s.fail()
		return refuse(http.StatusUnauthorized, "Ce code d'installation n'est pas le bon.")
	}
	return nil
}

func validPassword(p string) error {
	if utf8.RuneCountInString(p) < minPassword {
		return refuse(http.StatusUnprocessableEntity, "Le mot de passe doit contenir au moins 12 caractères.")
	}
	if len(p) > maxPassword {
		return refuse(http.StatusUnprocessableEntity, "Le mot de passe est trop long.")
	}
	return nil
}

// verify contrôle le mot de passe et le code. La réponse ne dit pas lequel
// des deux est faux.
func (s *Service) verify(ctx context.Context, password, digits string) error {
	if err := s.locked(); err != nil {
		return err
	}
	a, err := s.account(ctx)
	if err != nil {
		return err
	}
	secret, err := s.seal.Open(a.TotpSealed, "totp")
	if err != nil {
		return errors.New("la clé de Nexora ne correspond pas à la base de données")
	}
	good := len(password) <= maxPassword && checkPassword(a.PasswordHash, password)
	step, match := s.matchTOTP(digits, string(secret))
	if good && match {
		// Un code déjà utilisé ne sert pas deux fois.
		n, err := s.store.UseTotpStep(ctx, step)
		if err != nil {
			return err
		}
		if n == 1 {
			s.succeed()
			return nil
		}
		return refuse(http.StatusUnauthorized, "Ce code a déjà servi. Attendez le suivant.")
	}
	s.fail()
	s.journal(ctx, "Connexion refusée", "mot de passe ou code incorrect")
	return refuse(http.StatusUnauthorized, "Mot de passe ou code incorrect.")
}

func (s *Service) Login(ctx context.Context, password, digits, agent string) (string, error) {
	if err := s.verify(ctx, password, digits); err != nil {
		return "", err
	}
	return s.open(ctx, "mot de passe et code", agent)
}

func (s *Service) matchTOTP(digits, secret string) (int64, bool) {
	digits = strings.ReplaceAll(digits, " ", "")
	now := s.now()
	for _, shift := range []int64{0, -1, 1} {
		step := now.Unix()/totpPeriod + shift
		want, err := totp.GenerateCode(secret, time.Unix(step*totpPeriod, 0))
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(digits)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func (s *Service) locked() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wait := s.lockedTo.Sub(s.now()); wait > 0 {
		left := fmt.Sprintf("%d secondes", int(math.Ceil(wait.Seconds())))
		if wait > 2*time.Minute {
			left = fmt.Sprintf("%d minutes", int(math.Ceil(wait.Minutes())))
		}
		return refuse(http.StatusTooManyRequests, "Trop d'essais. Réessayez dans "+left+".")
	}
	return nil
}

func (s *Service) fail() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	if s.failures >= freeTries {
		wait := min(30*time.Second<<min(s.failures-freeTries, 8), maxLock)
		s.lockedTo = s.now().Add(wait)
	}
}

func (s *Service) succeed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures, s.lockedTo = 0, time.Time{}
}

// --- Sessions

func hashToken(token string) []byte { h := sha256.Sum256([]byte(token)); return h[:] }

func (s *Service) open(ctx context.Context, method, agent string) (string, error) {
	now := s.now().Unix()
	token := randomID(32)
	if err := s.store.DeleteOldSessions(ctx, db.DeleteOldSessionsParams{
		SeenBefore: now - int64(idleLimit.Seconds()), CreatedBefore: now - int64(totalLimit.Seconds()),
	}); err != nil {
		return "", err
	}
	err := s.store.CreateSession(ctx, db.CreateSessionParams{
		ID: randomID(9), TokenHash: hashToken(token), Method: method, Agent: clip(agent, 200),
		CreatedAt: now, SeenAt: now, FreshAt: now,
	})
	if err != nil {
		return "", err
	}
	s.journal(ctx, "Connexion", method)
	return token, nil
}

// Session renvoie la session du jeton, ou faux si elle n'est plus valable.
func (s *Service) Session(ctx context.Context, token string) (db.Session, bool) {
	if token == "" {
		return db.Session{}, false
	}
	sess, err := s.store.GetSession(ctx, hashToken(token))
	if err != nil {
		return db.Session{}, false
	}
	now := s.now()
	if now.Sub(time.Unix(sess.SeenAt, 0)) > idleLimit || now.Sub(time.Unix(sess.CreatedAt, 0)) > totalLimit {
		_, _ = s.store.DeleteSession(ctx, sess.ID)
		return db.Session{}, false
	}
	if now.Unix()-sess.SeenAt > 60 {
		_ = s.store.SeeSession(ctx, db.SeeSessionParams{SeenAt: now.Unix(), ID: sess.ID})
	}
	return sess, true
}

func (s *Service) Sessions(ctx context.Context) ([]db.Session, error) {
	return s.store.ListSessions(ctx)
}

func (s *Service) Close(ctx context.Context, id string) error {
	n, err := s.store.DeleteSession(ctx, id)
	if err == nil && n == 0 {
		return refuse(http.StatusNotFound, "Cette session n'existe plus.")
	}
	if err == nil {
		s.journal(ctx, "Session fermée", "")
	}
	return err
}

// Open dit si une session est encore ouverte, sans la prolonger.
func (s *Service) Open(ctx context.Context, id string) bool {
	list, err := s.store.ListSessions(ctx)
	if err != nil {
		return false
	}
	now := s.now()
	return slices.ContainsFunc(list, func(x db.Session) bool {
		return x.ID == id && now.Sub(time.Unix(x.CreatedAt, 0)) <= totalLimit
	})
}

// Fresh dit si l'identité a été vérifiée il y a peu. Les actions sensibles
// l'exigent.
func (s *Service) Fresh(sess db.Session) bool {
	return s.now().Sub(time.Unix(sess.FreshAt, 0)) < freshLimit
}

// Authorize contrôle une action sensible sur l'infrastructure.
func (s *Service) Authorize(sess db.Session) error { return s.needFresh(sess) }

// Record ajoute une action au journal.
func (s *Service) Record(ctx context.Context, action, detail string) { s.journal(ctx, action, detail) }

func (s *Service) needFresh(sess db.Session) error {
	if !s.Fresh(sess) {
		return refuse(http.StatusForbidden, "Confirmez d'abord votre identité.")
	}
	return nil
}

func (s *Service) Confirm(ctx context.Context, sess db.Session, password, digits string) error {
	if err := s.verify(ctx, password, digits); err != nil {
		return err
	}
	return s.store.FreshenSession(ctx, db.FreshenSessionParams{FreshAt: s.now().Unix(), ID: sess.ID})
}

func (s *Service) ChangePassword(ctx context.Context, sess db.Session, password string) error {
	if err := s.needFresh(sess); err != nil {
		return err
	}
	if err := validPassword(password); err != nil {
		return err
	}
	hash := hashPassword(password)
	return s.store.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetPassword(ctx, hash); err != nil {
			return err
		}
		if err := q.DeleteOtherSessions(ctx, sess.ID); err != nil {
			return err
		}
		return q.AddJournal(ctx, db.AddJournalParams{At: s.now().Unix(), Action: "Mot de passe changé", Detail: "les autres sessions sont fermées"})
	})
}

// Reset supprime le compte. Il ne s'appelle que depuis la machine.
func Reset(ctx context.Context, st *store.Store) error {
	return st.Tx(ctx, func(q *db.Queries) error {
		return errors.Join(q.DeleteSessions(ctx), q.DeletePasskeys(ctx), q.DeleteAccount(ctx),
			q.AddJournal(ctx, db.AddJournalParams{At: time.Now().Unix(), Action: "Compte réinitialisé", Detail: "depuis le serveur"}))
	})
}

func (s *Service) Journal(ctx context.Context, limit int64) ([]db.Journal, error) {
	return s.store.ListJournal(ctx, limit)
}

func (s *Service) journal(ctx context.Context, action, detail string) {
	_ = s.store.AddJournal(ctx, db.AddJournalParams{At: s.now().Unix(), Action: action, Detail: clip(detail, 200)})
}

func clip(s string, n int) string {
	r := []rune(s)
	return string(r[:min(len(r), n)])
}

// --- Passkeys

type owner struct {
	handle []byte
	creds  []webauthn.Credential
}

func (o owner) WebAuthnID() []byte                         { return o.handle }
func (o owner) WebAuthnName() string                       { return "Nexora" }
func (o owner) WebAuthnDisplayName() string                { return "Nexora" }
func (o owner) WebAuthnCredentials() []webauthn.Credential { return o.creds }

func (s *Service) owner(ctx context.Context) (owner, error) {
	a, err := s.account(ctx)
	if err != nil {
		return owner{}, err
	}
	rows, err := s.store.ListPasskeys(ctx)
	if err != nil {
		return owner{}, err
	}
	o := owner{handle: a.Handle}
	for _, r := range rows {
		var c webauthn.Credential
		if json.Unmarshal([]byte(r.Credential), &c) == nil {
			o.creds = append(o.creds, c)
		}
	}
	return o, nil
}

// Site est l'adresse vue par le navigateur, déjà contrôlée par l'API.
type Site struct{ Host, Origin string }

func (site Site) webauthn() (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{
		RPID: site.Host, RPDisplayName: "Nexora", RPOrigins: []string{site.Origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
}

func (s *Service) remember(data webauthn.SessionData) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, c := range s.ceremony {
		if now.After(c.until) {
			delete(s.ceremony, id)
		}
	}
	// Sans plafond, des demandes répétées rempliraient la mémoire.
	if len(s.ceremony) > 200 {
		clear(s.ceremony)
	}
	id := randomID(18)
	s.ceremony[id] = ceremony{data, now.Add(5 * time.Minute)}
	return id
}

func (s *Service) recall(id string) (webauthn.SessionData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.ceremony[id]
	delete(s.ceremony, id)
	if !ok || s.now().After(c.until) {
		return webauthn.SessionData{}, refuse(http.StatusConflict, "La demande a expiré. Recommencez.")
	}
	return c.data, nil
}

func (s *Service) StartPasskey(ctx context.Context, sess db.Session, site Site) (string, *protocol.CredentialCreation, error) {
	if err := s.needFresh(sess); err != nil {
		return "", nil, err
	}
	o, err := s.owner(ctx)
	if err != nil {
		return "", nil, err
	}
	w, err := site.webauthn()
	if err != nil {
		return "", nil, err
	}
	creation, data, err := w.BeginRegistration(o, webauthn.WithExclusions(webauthn.Credentials(o.creds).CredentialDescriptors()))
	if err != nil {
		return "", nil, err
	}
	return s.remember(*data), creation, nil
}

func (s *Service) FinishPasskey(ctx context.Context, sess db.Session, site Site, id, name string, body []byte) error {
	if err := s.needFresh(sess); err != nil {
		return err
	}
	data, err := s.recall(id)
	if err != nil {
		return err
	}
	o, err := s.owner(ctx)
	if err != nil {
		return err
	}
	w, err := site.webauthn()
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return refuse(http.StatusBadRequest, "La réponse de la passkey est illisible.")
	}
	cred, err := w.CreateCredential(o, data, parsed)
	if err != nil {
		return refuse(http.StatusBadRequest, "La passkey n'a pas pu être vérifiée.")
	}
	if name = strings.TrimSpace(clip(name, 60)); name == "" {
		name = "Passkey"
	}
	saved, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	if err := s.store.AddPasskey(ctx, db.AddPasskeyParams{ID: credentialID(cred), Name: name, Credential: string(saved), CreatedAt: s.now().Unix()}); err != nil {
		return err
	}
	s.journal(ctx, "Passkey ajoutée", name)
	return nil
}

func credentialID(c *webauthn.Credential) string { return base64.RawURLEncoding.EncodeToString(c.ID) }

func (s *Service) Passkeys(ctx context.Context) ([]db.Passkey, error) {
	return s.store.ListPasskeys(ctx)
}

func (s *Service) DeletePasskey(ctx context.Context, sess db.Session, id string) error {
	if err := s.needFresh(sess); err != nil {
		return err
	}
	n, err := s.store.DeletePasskey(ctx, id)
	if err == nil && n == 0 {
		return refuse(http.StatusNotFound, "Cette passkey n'existe plus.")
	}
	if err == nil {
		s.journal(ctx, "Passkey supprimée", "")
	}
	return err
}

func (s *Service) StartPasskeyLogin(ctx context.Context, site Site) (string, *protocol.CredentialAssertion, error) {
	if _, err := s.account(ctx); err != nil {
		return "", nil, err
	}
	w, err := site.webauthn()
	if err != nil {
		return "", nil, err
	}
	assertion, data, err := w.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	return s.remember(*data), assertion, nil
}

func (s *Service) FinishPasskeyLogin(ctx context.Context, site Site, id string, body []byte, agent string) (string, error) {
	data, err := s.recall(id)
	if err != nil {
		return "", err
	}
	o, err := s.owner(ctx)
	if err != nil {
		return "", err
	}
	w, err := site.webauthn()
	if err != nil {
		return "", err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return "", refuse(http.StatusBadRequest, "La réponse de la passkey est illisible.")
	}
	find := func(_, handle []byte) (webauthn.User, error) {
		if !bytes.Equal(handle, o.handle) {
			return nil, errors.New("compte inconnu")
		}
		return o, nil
	}
	cred, err := w.ValidateDiscoverableLogin(find, data, parsed)
	if err != nil || cred.Authenticator.CloneWarning {
		s.journal(ctx, "Connexion refusée", "passkey non reconnue")
		return "", refuse(http.StatusUnauthorized, "Cette passkey n'est pas reconnue.")
	}
	saved, err := json.Marshal(cred)
	if err != nil {
		return "", err
	}
	if err := s.store.UsePasskey(ctx, db.UsePasskeyParams{Credential: string(saved), UsedAt: s.now().Unix(), ID: credentialID(cred)}); err != nil {
		return "", err
	}
	s.succeed()
	return s.open(ctx, "passkey", agent)
}
