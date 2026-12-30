package gitwatch

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyLinks = "gitwatch"
	every    = 2 * time.Minute
	settle   = 5 * time.Minute // laissé au service pour démarrer
	maxLinks = 40
)

type Status string

const (
	Fresh     Status = "fresh"     // le service a la dernière image
	Waiting   Status = "waiting"   // l'envoi est vu, son image pas encore
	Ready     Status = "ready"     // l'image attend votre accord
	Deploying Status = "deploying" // le service change de version
	Failed    Status = "failed"
)

// Rule dit quel service suit quelle branche.
type Rule struct {
	Address      string    `json:"address" minLength:"3" maxLength:"300"`
	Branch       string    `json:"branch" minLength:"1" maxLength:"200"`
	Service      string    `json:"service" minLength:"1" maxLength:"128"`
	Orchestrator core.Kind `json:"orchestrator" enum:"swarm,compose,kubernetes"`
	// Follow est l'étiquette suivie, ou « sha-* » si chaque envoi a la sienne.
	Follow string `json:"follow" minLength:"1" maxLength:"128"`
	Auto   bool   `json:"auto"`
}

// GitLink est une règle et ce que Nexora en sait.
type GitLink struct {
	ID string `json:"id"`
	Rule
	Private bool        `json:"private"` // un jeton est enregistré
	Status  Status      `json:"status" enum:"fresh,waiting,ready,deploying,failed"`
	Text    string      `json:"text"`
	Commit  core.Commit `json:"commit"`
	SeenAt  time.Time   `json:"seenAt"`
	Image   string      `json:"image"`
	// Revision est l'envoi dont vient l'image trouvée, si elle le dit.
	Revision string    `json:"revision"`
	Checked  time.Time `json:"checkedAt"`
	Done     time.Time `json:"doneAt"`
}

// saved est un lien tel qu'il est gardé. Rien d'autre n'en sort.
type saved struct {
	GitLink
	Token  []byte `json:"token,omitempty"`
	Digest string `json:"digest"`
	// Base est l'empreinte en place quand l'orchestrateur ne la donne pas.
	Base string `json:"base"`
	// Tried est la dernière empreinte déployée : si le service revient en
	// arrière, elle n'est pas essayée en boucle.
	Tried string `json:"tried"`
	Told  string `json:"told"`
}

type Infra interface {
	core.GitReader
	View() state.View
	Draft(ctx context.Context, id string) (core.Draft, error)
	UpdateService(ctx context.Context, id string, o core.DraftOrder) error
}

type Keeper struct {
	Store *store.Store
	Seal  *auth.Sealer
	Infra Infra
	// For donne l'accès au registre d'une image.
	For    func(ctx context.Context, image string) (*core.RegistryAuth, error)
	Alert  func(ctx context.Context, title, text string, good bool)
	Record func(ctx context.Context, action, detail string)

	mu   sync.Mutex // écriture
	turn sync.Mutex // un seul passage à la fois
}

func (k *Keeper) load(ctx context.Context) ([]saved, error) {
	raw, err := k.Store.GetSetting(ctx, keyLinks)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []saved
	return out, json.Unmarshal(raw, &out)
}

func (k *Keeper) change(ctx context.Context, edit func([]saved) ([]saved, error)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	list, err := k.load(ctx)
	if err != nil {
		return err
	}
	if list, err = edit(list); err != nil {
		return err
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return k.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyLinks, Value: raw})
}

func at(list []saved, id string) int {
	return slices.IndexFunc(list, func(s saved) bool { return s.ID == id })
}

func (k *Keeper) List(ctx context.Context) ([]GitLink, error) {
	list, err := k.load(ctx)
	out := []GitLink{}
	for _, s := range list {
		out = append(out, s.GitLink)
	}
	return out, err
}

var (
	short  = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	branch = regexp.MustCompile(`^[\w][\w./+@#-]*$`)
	tag    = regexp.MustCompile(`^[\w][\w.-]{0,127}$`)
)

// Clean ramène l'adresse collée depuis un navigateur ou « git clone » à celle du
// dépôt.
func Clean(address string) (string, error) {
	a := strings.TrimSpace(address)
	if short.MatchString(a) && !strings.Contains(strings.SplitN(a, "/", 2)[0], ".") {
		a = "https://github.com/" + a
	}
	if rest, ok := strings.CutPrefix(a, "git@"); ok {
		a = "https://" + strings.Replace(rest, ":", "/", 1)
	}
	if !strings.Contains(a, "://") {
		a = "https://" + a
	}
	u, err := url.Parse(a)
	if err != nil || u.Host == "" || u.Scheme != "https" || u.User != nil {
		return "", core.Refusal("L'adresse du dépôt ressemble à « https://github.com/nom/projet ».")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if u.Host == "github.com" && len(parts) > 2 {
		parts = parts[:2]
	}
	if len(parts) < 2 {
		return "", core.Refusal("Il manque le nom du projet dans l'adresse du dépôt.")
	}
	return "https://" + strings.ToLower(u.Host) + "/" + strings.TrimSuffix(strings.Join(parts, "/"), ".git") + ".git", nil
}

// Save ajoute un lien, ou change le sien. Un jeton vide garde celui en place,
// forget l'efface.
func (k *Keeper) Save(ctx context.Context, id string, r Rule, token string, forget bool) (string, error) {
	var err error
	if r.Address, err = Clean(r.Address); err != nil {
		return "", err
	}
	if !branch.MatchString(r.Branch) || strings.Contains(r.Branch, "..") {
		return "", core.Refusal("Le nom de la branche n'est pas valable.")
	}
	if r.Follow != core.EachPush && !tag.MatchString(r.Follow) {
		return "", core.Refusal("La version à suivre ressemble à « main », ou « sha-* » si chaque envoi publie la sienne.")
	}
	if _, err := k.service(r); err != nil {
		return "", err
	}
	made := id == ""
	if made {
		id = strings.ToLower(rand.Text())
	}
	err = k.change(ctx, func(list []saved) ([]saved, error) {
		i := at(list, id)
		if slices.ContainsFunc(list, func(s saved) bool {
			return s.ID != id && s.Service == r.Service && s.Orchestrator == r.Orchestrator
		}) {
			return nil, core.Refusal("Le service " + r.Service + " suit déjà un dépôt.")
		}
		if made {
			if len(list) >= maxLinks {
				return nil, core.Refusal("Nexora suit déjà 40 dépôts, sa limite.")
			}
			list, i = append(list, saved{GitLink: GitLink{ID: id, Status: Waiting}}), len(list)
		} else if i < 0 {
			return nil, core.ErrNotFound
		}
		s := &list[i]
		if was := s.Rule; was.Address != r.Address || was.Branch != r.Branch || was.Service != r.Service || was.Orchestrator != r.Orchestrator || was.Follow != r.Follow {
			// Ce que Nexora savait ne vaut plus pour cette nouvelle règle.
			s.GitLink = GitLink{ID: id, Status: Waiting, Private: s.Private}
			s.Digest, s.Base, s.Tried, s.Told = "", "", "", ""
		}
		s.Rule = r
		if token != "" {
			s.Token, s.Private = k.Seal.Seal([]byte(token), keyLinks+":"+id), true
		} else if forget {
			s.Token, s.Private = nil, false
		}
		return list, nil
	})
	return id, err
}

func (k *Keeper) Delete(ctx context.Context, id string) (GitLink, error) {
	var gone GitLink
	err := k.change(ctx, func(list []saved) ([]saved, error) {
		i := at(list, id)
		if i < 0 {
			return nil, core.ErrNotFound
		}
		gone = list[i].GitLink
		return slices.Delete(list, i, i+1), nil
	})
	return gone, err
}

func (k *Keeper) service(r Rule) (core.Service, error) {
	view := k.Infra.View()
	i := slices.IndexFunc(view.Services, func(s core.Service) bool { return s.Name == r.Service && s.Orchestrator == r.Orchestrator })
	if i < 0 {
		return core.Service{}, core.Refusal("Le service " + r.Service + " n'existe plus.")
	}
	return view.Services[i], nil
}

func (k *Keeper) Loop(ctx context.Context) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if v := k.Infra.View(); !v.Ready || !v.Online {
			continue
		}
		if err := k.Check(ctx, ""); err != nil && ctx.Err() == nil {
			slog.Error("suivre les dépôts Git", "erreur", err)
		}
	}
}

func name(image string) (repo, tag string) {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i], image[i+1:]
	}
	return image, "latest"
}

// Check relit un lien, ou tous si id est vide, puis déploie ce qui doit l'être.
func (k *Keeper) Check(ctx context.Context, id string) error {
	k.turn.Lock()
	defer k.turn.Unlock()
	list, err := k.load(ctx)
	if err != nil {
		return err
	}
	if id != "" {
		i := at(list, id)
		if i < 0 {
			return core.ErrNotFound
		}
		list = list[i : i+1]
	}
	asked, services, queries := []saved{}, []core.Service{}, []core.GitQuery{}
	for _, l := range list {
		s, err := k.service(l.Rule)
		if err != nil {
			k.note(ctx, l, func(l *saved) { l.Status, l.Text = Failed, err.Error() })
			continue
		}
		repo, _ := name(s.Image)
		q := core.GitQuery{Address: l.Address, Branch: l.Branch, Known: l.Commit.Sha, Image: repo, Follow: l.Follow, Seen: []string{l.Digest}}
		if l.Token != nil {
			plain, err := k.Seal.Open(l.Token, keyLinks+":"+l.ID)
			if err != nil {
				return err
			}
			q.Token = string(plain)
		}
		if q.Auth, err = k.For(ctx, repo); err != nil {
			return err
		}
		asked, services, queries = append(asked, l), append(services, s), append(queries, q)
	}
	if len(queries) == 0 {
		return nil
	}
	answers, err := k.Infra.AskGit(ctx, queries)
	if err != nil {
		return err
	}
	if len(answers) != len(queries) {
		return errors.New("réponses incomplètes sur les dépôts")
	}
	for i, l := range asked {
		tell, deploy := false, false
		k.note(ctx, l, func(l *saved) { tell, deploy = l.read(services[i], answers[i], time.Now()) })
		if tell {
			k.Alert(ctx, "Nouvelle version prête pour "+l.Service, "Elle attend votre accord sur la page Registres de Nexora.", true)
		}
		if deploy {
			if err := k.deploy(ctx, l.ID); err != nil {
				slog.Warn("déployer depuis Git", "service", l.Service, "erreur", err)
			}
		}
	}
	return nil
}

// note écrit sur un lien, sauf si sa règle a changé entre-temps.
func (k *Keeper) note(ctx context.Context, l saved, edit func(*saved)) {
	err := k.change(ctx, func(list []saved) ([]saved, error) {
		if i := at(list, l.ID); i >= 0 && list[i].Rule == l.Rule {
			edit(&list[i])
		}
		return list, nil
	})
	if err != nil {
		slog.Error("noter un déploiement depuis Git", "erreur", err)
	}
}

// read compare l'image publiée à celle du service.
func (l *saved) read(s core.Service, a core.GitAnswer, now time.Time) (tell, deploy bool) {
	l.Checked = now
	if a.Commit.Sha != "" && a.Commit.Sha != l.Commit.Sha {
		l.Commit, l.SeenAt = a.Commit, now
	}
	if a.Refused != "" {
		l.Status, l.Text = Failed, a.Refused
		return false, false
	}
	l.Text = ""
	if a.Image == "" {
		if l.Status = Waiting; l.Follow != core.EachPush {
			l.Status, l.Text = Failed, "La version « "+l.Follow+" » n'existe pas dans le registre."
		} else if now.Sub(l.SeenAt) > time.Hour {
			l.Text = "Aucune image depuis plus d'une heure. Regardez si sa construction a échoué."
		}
		return false, false
	}
	if a.Digest != l.Digest {
		l.Digest, l.Revision = a.Digest, a.Revision
		if l.Follow == core.EachPush {
			l.Revision = l.Commit.Sha
		}
	}
	l.Image = a.Image
	image, running := s.Image, cmp.Or(s.Digest, l.Base)
	if repo, t := name(image); repo+":"+t == a.Image {
		if running == "" {
			// Rien ne dit quelle image tourne : partir du principe que c'est celle-ci.
			l.Base, running = a.Digest, a.Digest
		}
		if running == a.Digest {
			l.Status = Fresh
			if l.Revision != "" && !strings.HasPrefix(l.Commit.Sha, l.Revision) {
				l.Status = Waiting // l'image du dernier envoi se construit encore
			}
			return false, false
		}
	}
	if a.Digest == l.Tried {
		gave := s.Undone && now.Sub(l.Done) > 30*time.Second // Swarm a déjà renoncé
		if !gave && now.Sub(l.Done) < settle || s.State == core.StateUpdating || s.State == core.StateStarting {
			l.Status = Deploying
			return false, false
		}
		l.Status, l.Text = Failed, "Cette version a été essayée, mais le service est revenu à la précédente."
		return false, false
	}
	l.Status = Ready
	if l.Auto {
		return false, true
	}
	tell = l.Told != a.Digest
	l.Told = a.Digest
	return tell, false
}

// Deploy met en place l'image prête, à la demande.
func (k *Keeper) Deploy(ctx context.Context, id string) error {
	k.turn.Lock()
	defer k.turn.Unlock()
	return k.deploy(ctx, id)
}

func (k *Keeper) deploy(ctx context.Context, id string) error {
	list, err := k.load(ctx)
	if err != nil {
		return err
	}
	i := at(list, id)
	if i < 0 {
		return core.ErrNotFound
	}
	l := list[i]
	if l.Image == "" || (l.Status != Ready && l.Status != Failed) {
		return core.Refusal("Aucune nouvelle version n'est prête.")
	}
	err = k.update(ctx, l)
	text := ""
	if err != nil {
		var said core.Refusal
		if text = "Le détail est dans les logs de Nexora."; errors.As(err, &said) {
			text = said.Error()
		}
	}
	k.note(ctx, l, func(l *saved) {
		l.Tried, l.Done = l.Digest, time.Now()
		if l.Status = Deploying; err != nil {
			l.Status, l.Text = Failed, text
			return
		}
		if l.Text = ""; l.Base != "" {
			l.Base = l.Digest
		}
	})
	if err != nil {
		k.Alert(ctx, "Déploiement de "+l.Service+" en échec", text, false)
		return err
	}
	k.Record(ctx, "Service déployé depuis Git", l.Service+", "+l.Image)
	return nil
}

func (k *Keeper) update(ctx context.Context, l saved) error {
	s, err := k.service(l.Rule)
	if err != nil {
		return err
	}
	d, err := k.Infra.Draft(ctx, s.ID)
	if err != nil {
		return err
	}
	d.Refresh = d.Image == l.Image
	d.Image = l.Image
	if l.Orchestrator == core.KindSwarm {
		d.AutoRollback = true // si elle ne démarre pas, l'ancienne revient
	}
	access, err := k.For(ctx, d.Image)
	if err != nil {
		return err
	}
	return k.Infra.UpdateService(ctx, s.ID, core.DraftOrder{Draft: d, Auth: access})
}
