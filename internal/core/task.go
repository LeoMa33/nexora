package core

import (
	"cmp"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/LeoMa33/nexora/internal/cron"
)

// Task est ce qu'un travail a de plus qu'un service : il démarre, finit, puis
// s'arrête jusqu'au passage suivant.
type Task struct {
	// Schedule est écrit comme dans cron. Vide : à la demande.
	Schedule string `json:"schedule"`
	Zone     string `json:"zone"`
	Active   bool   `json:"active"`
	Retries  int    `json:"retries"`
	// Command reste vide et Hidden vaut vrai si la commande contient un secret.
	Command string `json:"command"`
	Hidden  bool   `json:"hidden"`
	// Shell est vrai si la commande passe par « sh -c ».
	Shell bool `json:"shell"`
	// Fixed est vrai pour un travail que son orchestrateur ne sait pas relancer.
	Fixed bool       `json:"fixed"`
	Next  *time.Time `json:"next,omitempty"`
	Runs  []TaskRun  `json:"runs"`
}

// TaskRun est un passage. Ses nouveaux essais en font partie.
type TaskRun struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	End    time.Time `json:"end"`
	State  string    `json:"state" enum:"running,done,failed"`
	Reason string    `json:"reason"`
}

// TaskOrder crée une tâche ou change la sienne.
type TaskOrder struct {
	Name  string `json:"name" maxLength:"63"`
	Stack string `json:"stack" maxLength:"63"`
	Kube  bool   `json:"kube"`
	// From est un service dont la tâche reprend les variables, les secrets, les
	// volumes et les réseaux. Leur valeur ne quitte pas l'orchestrateur.
	From     string `json:"from,omitempty" maxLength:"64"`
	Image    string `json:"image" minLength:"1" maxLength:"400"`
	Command  string `json:"command" maxLength:"4000"`
	Shell    bool   `json:"shell"`
	Schedule string `json:"schedule" maxLength:"100"`
	Zone     string `json:"zone" maxLength:"60"`
	Retries  int    `json:"retries" minimum:"0" maximum:"10"`
	// Keep garde la commande en place : elle contient un secret.
	Keep bool          `json:"keep,omitempty"`
	Auth *RegistryAuth `json:"auth,omitempty"`
}

type TaskTurn string

const (
	TaskRunNow TaskTurn = "run"
	TaskPause  TaskTurn = "pause"
	TaskResume TaskTurn = "resume"
)

// TaskKeeper tient les tâches d'un orchestrateur.
type TaskKeeper interface {
	// SaveTask crée une tâche si id est vide.
	SaveTask(ctx context.Context, id string, o TaskOrder) (Created, error)
	TurnTask(ctx context.Context, id string, t TaskTurn) error
}

func (o TaskOrder) FullName() string {
	d := Draft{Name: o.Name, Stack: o.Stack}
	if o.Kube {
		d.Orchestrator = KindKubernetes
	}
	return d.FullName()
}

func (o TaskOrder) Check() error {
	switch {
	case o.Kube && !ValidKubeObject(o.Name):
		return Refusal("Dans Kubernetes, le nom d'une tâche ne contient que des minuscules, des chiffres et des tirets.")
	case o.Kube && len(o.Name) > 52:
		return Refusal("Dans Kubernetes, le nom d'une tâche fait 52 caractères au plus.")
	case !o.Kube && !serviceName.MatchString(o.FullName()):
		return Refusal("Le nom d'une tâche contient des lettres sans accent, des chiffres et des tirets, 63 au plus avec celui de la stack.")
	case Reserved(o.Stack), Reserved(o.FullName()):
		return Refusal("Ce nom est réservé à Nexora.")
	case strings.ContainsAny(o.Image, " \t\n"):
		return Refusal("Le nom de l'image contient un espace.")
	case o.Shell && strings.TrimSpace(o.Command) == "" && !o.Keep:
		return Refusal("Indiquez la commande à lancer.")
	}
	if o.Kube {
		if err := ValidSpace(o.Stack); err != nil {
			return err
		}
	}
	if _, err := o.Args(); err != nil {
		return err
	}
	_, err := NextRun(o.Schedule, o.Zone, time.Now())
	return err
}

// NextRun donne le prochain passage, rien pour une tâche à la demande.
func NextRun(schedule, zone string, after time.Time) (*time.Time, error) {
	if schedule == "" {
		return nil, nil
	}
	s, err := cron.Parse(schedule)
	if err != nil {
		return nil, Refusal("Horaire refusé, " + err.Error() + ".")
	}
	place, err := time.LoadLocation(zone)
	if err != nil {
		return nil, Refusal("Le fuseau horaire « " + zone + " » n'existe pas.")
	}
	at := s.Next(after.In(place))
	if at.IsZero() {
		return nil, Refusal("Cet horaire n'arrive jamais.")
	}
	return &at, nil
}

// Args découpe la commande en mots, guillemets compris.
func (o TaskOrder) Args() ([]string, error) {
	if o.Shell || o.Keep {
		return []string{o.Command}, nil
	}
	out, word, quote, open := []string{}, strings.Builder{}, rune(0), false
	escaped := false
	for _, c := range o.Command {
		switch {
		case escaped:
			word.WriteRune(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped, open = true, true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(c)
		case c == '"' || c == '\'':
			quote, open = c, true
		case c == ' ' || c == '\n' || c == '\t':
			if open {
				out = append(out, word.String())
				word.Reset()
				open = false
			}
		default:
			word.WriteRune(c)
			open = true
		}
	}
	if quote != 0 || escaped {
		return nil, Refusal("Un guillemet n'est pas refermé dans la commande.")
	}
	if open {
		out = append(out, word.String())
	}
	return out, nil
}

var plain = regexp.MustCompile(`^[a-zA-Z0-9_./:=@%+,-]+$`)

// Read remplit la commande d'une tâche à partir de ce que l'orchestrateur lance.
func (t *Task) Read(entry, args []string) {
	if len(entry) == 2 && strings.HasSuffix(entry[0], "sh") && entry[1] == "-c" && len(args) == 1 {
		t.Command, t.Shell = args[0], true
	} else {
		words := []string{}
		for _, a := range append(append([]string{}, entry...), args...) {
			if !plain.MatchString(a) {
				a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
			}
			words = append(words, a)
		}
		t.Command = strings.Join(words, " ")
	}
	if HidesSecret(append(append([]string{}, entry...), args...)) {
		t.Command, t.Hidden = "", true
	}
}

// State résume une tâche par son dernier passage.
func (t *Task) State(latest []ServiceTask) (ServiceState, string) {
	issue := ""
	if len(latest) > 0 {
		issue = latest[0].Error
	}
	if len(t.Runs) == 0 {
		return StateStopped, ""
	}
	switch r := t.Runs[0]; r.State {
	case "running":
		return StateOK, issue
	case "done":
		return StateDone, ""
	default:
		return StateDown, cmp.Or(issue, r.Reason)
	}
}
