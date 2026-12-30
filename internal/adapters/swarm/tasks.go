package swarm

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	labelWhen = "nexora.task.when"  // horaire, écrit comme dans cron
	labelZone = "nexora.task.zone"  // son fuseau
	labelOff  = "nexora.task.off"   // « 1 » quand l'horaire est en pause
	labelLast = "nexora.task.since" // moment à partir duquel chercher le passage suivant

	taskEvery = 10 * time.Second
	// Un passage manqué de plus longtemps attend le suivant.
	taskLate  = time.Hour
	retryWait = 15 * time.Second
	maxRuns   = 10
)

var _ core.TaskKeeper = (*Reader)(nil)

var errBusy = core.Refusal("Cette tâche est en train de tourner. Attendez sa fin.")

func isJob(s swarm.ServiceSpec) bool { return s.Mode.ReplicatedJob != nil || s.Mode.GlobalJob != nil }

// taskOf lit les réglages d'un travail et ses derniers passages.
func taskOf(s swarm.Service, tasks []swarm.Task, now time.Time) *core.Task {
	l := s.Spec.Labels
	out := &core.Task{Schedule: l[labelWhen], Zone: l[labelZone], Active: l[labelWhen] != "" && l[labelOff] == "", Fixed: s.Spec.Mode.GlobalJob != nil, Runs: []core.TaskRun{}}
	if p := s.Spec.TaskTemplate.RestartPolicy; p != nil && p.MaxAttempts != nil && p.Condition != swarm.RestartPolicyConditionNone {
		out.Retries = int(*p.MaxAttempts)
	}
	if c := s.Spec.TaskTemplate.ContainerSpec; c != nil {
		out.Read(c.Command, c.Args)
	}
	if out.Active {
		if next, err := core.NextRun(out.Schedule, out.Zone, since(s)); err == nil && next != nil {
			if next.Before(now) { // sur le point de partir
				next = &now
			}
			out.Next = new(next.Truncate(time.Second))
		}
	}
	// Un passage réunit les essais d'une même itération.
	rounds := map[uint64][]swarm.Task{}
	for _, t := range tasks {
		if t.JobIteration != nil {
			rounds[t.JobIteration.Index] = append(rounds[t.JobIteration.Index], t)
		}
	}
	for _, i := range slices.Backward(slices.Sorted(maps.Keys(rounds))) {
		if len(out.Runs) == maxRuns {
			break
		}
		list := rounds[i]
		slices.SortFunc(list, func(a, b swarm.Task) int { return a.CreatedAt.Compare(b.CreatedAt) })
		last := list[len(list)-1]
		run := core.TaskRun{ID: strconv.FormatUint(i, 10), At: list[0].CreatedAt, End: last.Status.Timestamp, State: "running", Reason: last.Status.Err}
		current := s.JobStatus != nil && s.JobStatus.JobIteration.Index == i
		switch last.Status.State {
		case swarm.TaskStateComplete:
			run.State, run.Reason = "done", ""
		case swarm.TaskStateFailed, swarm.TaskStateRejected, swarm.TaskStateShutdown, swarm.TaskStateRemove, swarm.TaskStateOrphaned:
			// Swarm lance un nouvel essai un peu après l'échec du précédent.
			if !current || len(list) > out.Retries || now.Sub(run.End) > 4*retryWait {
				run.State = "failed"
			}
		default:
			if !current {
				run.State = "failed"
			}
		}
		if run.State == "failed" {
			run.Reason = core.Explain(run.Reason)
		}
		if run.State == "running" {
			run.End = time.Time{}
		}
		out.Runs = append(out.Runs, run)
	}
	return out
}

func since(s swarm.Service) time.Time {
	at, err := time.Parse(time.RFC3339, s.Spec.Labels[labelLast])
	if err != nil {
		return s.CreatedAt
	}
	return at
}

// SaveTask crée ou modifie une tâche. Swarm relance un travail à chaque
// changement : le modifier remet donc à zéro le nombre de passages voulus.
func (r *Reader) SaveTask(ctx context.Context, id string, o core.TaskOrder) (core.Created, error) {
	if err := o.Check(); err != nil {
		return core.Created{}, err
	}
	r.ops.Lock()
	defer r.ops.Unlock()
	auth := encodeAuth(o.Auth)
	if id != "" {
		err := r.turnTask(ctx, id, func(s *swarm.Service) error {
			if s.Spec.Name != o.FullName() {
				return core.Refusal("Swarm ne sait pas renommer une tâche.")
			}
			return plan(&s.Spec, o)
		}, auth)
		return core.Created{ID: id}, err
	}
	list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return core.Created{}, err
	}
	if slices.ContainsFunc(list.Items, func(s swarm.Service) bool { return s.Spec.Name == o.FullName() }) {
		return core.Created{}, core.Refusal("Un service ou une tâche porte déjà ce nom.")
	}
	inner := map[string]string{}
	spec := swarm.ServiceSpec{
		Annotations:  swarm.Annotations{Name: o.FullName(), Labels: map[string]string{labelManaged: "1"}},
		TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Privileges: &swarm.Privileges{NoNewPrivileges: true}}},
	}
	if o.From != "" {
		i := slices.IndexFunc(list.Items, func(s swarm.Service) bool { return s.ID == o.From })
		if i < 0 {
			return core.Created{}, core.Refusal("Le service à reprendre n'existe plus dans Swarm.")
		}
		if isOwn(list.Items[i].Spec.Name, list.Items[i].Spec.Labels) {
			return core.Created{}, errOwn
		}
		from := cloneSpec(list.Items[i].Spec)
		t := from.TaskTemplate
		if t.ContainerSpec == nil {
			return core.Created{}, core.Refusal("Ce service n'a pas de conteneur à reprendre.")
		}
		spec.TaskTemplate = swarm.TaskSpec{ContainerSpec: t.ContainerSpec, Resources: t.Resources, Networks: t.Networks, LogDriver: t.LogDriver}
		if t.Placement != nil {
			spec.TaskTemplate.Placement = &swarm.Placement{Constraints: t.Placement.Constraints, Platforms: t.Placement.Platforms}
		}
		for i := range spec.TaskTemplate.Networks {
			spec.TaskTemplate.Networks[i].Aliases = nil // ces noms sont ceux du service
		}
		// La copie ne sert personne : ni contrôle de santé, ni nom d'hôte.
		t.ContainerSpec.Healthcheck, t.ContainerSpec.Hostname = &container.HealthConfig{Test: []string{"NONE"}}, ""
	}
	if o.Stack != "" {
		spec.Labels[labelStack], inner[labelStack] = o.Stack, o.Stack
	}
	spec.TaskTemplate.ContainerSpec.Labels = inner
	if err := plan(&spec, o); err != nil {
		return core.Created{}, err
	}
	res, err := r.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, EncodedRegistryAuth: auth, QueryRegistry: true})
	if err != nil {
		return core.Created{}, explain(err)
	}
	return core.Created{ID: res.ID}, nil
}

// plan pose les réglages d'une tâche, sans la lancer.
func plan(spec *swarm.ServiceSpec, o core.TaskOrder) error {
	args, err := o.Args()
	if err != nil {
		return err
	}
	c := spec.TaskTemplate.ContainerSpec
	if was, _, _ := cutImage(c.Image); was != o.Image {
		c.Image = o.Image
	}
	switch {
	case o.Keep:
	case o.Shell:
		c.Command, c.Args = []string{"/bin/sh", "-c"}, args
	case len(c.Command) > 0: // elle remplaçait déjà le programme de l'image
		c.Command, c.Args = args, nil
	default:
		c.Args = args
	}
	spec.TaskTemplate.RestartPolicy = &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionNone}
	if o.Retries > 0 {
		spec.TaskTemplate.RestartPolicy = &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionOnFailure, MaxAttempts: new(uint64(o.Retries)), Delay: new(retryWait)}
	}
	if o.Schedule == "" {
		delete(spec.Labels, labelWhen)
		delete(spec.Labels, labelZone)
		delete(spec.Labels, labelOff)
	} else {
		spec.Labels[labelWhen], spec.Labels[labelZone] = o.Schedule, o.Zone
	}
	want(spec, 0)
	spec.Labels[labelLast] = time.Now().UTC().Format(time.RFC3339)
	return nil
}

func cutImage(image string) (name, digest string, ok bool) {
	for i, c := range image {
		if c == '@' {
			return image[:i], image[i+1:], true
		}
	}
	return image, "", false
}

func want(spec *swarm.ServiceSpec, n uint64) {
	spec.Mode = swarm.ServiceMode{ReplicatedJob: &swarm.ReplicatedJob{MaxConcurrent: &n, TotalCompletions: new(n)}}
}

// turnTask applique un changement à une tâche qui ne tourne pas.
func (r *Reader) turnTask(ctx context.Context, id string, change func(*swarm.Service) error, auth string) error {
	res, err := r.docker.ServiceInspect(ctx, id, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	s := res.Service
	switch {
	case isOwn(s.Spec.Name, s.Spec.Labels):
		return errOwn
	case s.Spec.Mode.ReplicatedJob == nil:
		return core.Refusal("Ce service n'est pas une tâche que Nexora sait lancer.")
	}
	if busy, err := r.busy(ctx, s); err != nil {
		return err
	} else if busy {
		return errBusy
	}
	old := imageOf(s.Spec)
	if s.Spec.Labels == nil {
		s.Spec.Labels = map[string]string{}
	}
	if err := change(&s); err != nil {
		return err
	}
	opts := client.ServiceUpdateOptions{Version: s.Version, Spec: s.Spec, EncodedRegistryAuth: auth, QueryRegistry: imageOf(s.Spec) != old}
	if auth == "" {
		opts.RegistryAuthFrom = swarm.RegistryAuthFromSpec
	}
	if _, err = r.docker.ServiceUpdate(ctx, id, opts); err != nil {
		return explain(err)
	}
	return nil
}

// rest évite qu'un changement, un secret remplacé par exemple, ne lance une tâche
// ou n'en coupe une qui tourne.
func (r *Reader) rest(ctx context.Context, s *swarm.Service) error {
	if s.Spec.Mode.ReplicatedJob == nil {
		return nil
	}
	if busy, err := r.busy(ctx, *s); err != nil {
		return err
	} else if busy {
		return errBusy
	}
	want(&s.Spec, 0)
	s.Spec.UpdateConfig, s.Spec.RollbackConfig = nil, nil
	return nil
}

func (r *Reader) busy(ctx context.Context, s swarm.Service) (bool, error) {
	tasks, err := r.docker.TaskList(ctx, client.TaskListOptions{Filters: client.Filters{}.Add("service", s.ID)})
	if err != nil {
		return false, err
	}
	t := taskOf(s, tasks.Items, time.Now())
	return len(t.Runs) > 0 && t.Runs[0].State == "running", nil
}

func (r *Reader) TurnTask(ctx context.Context, id string, t core.TaskTurn) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	return r.turnTask(ctx, id, func(s *swarm.Service) error {
		switch t {
		case core.TaskRunNow:
			launch(&s.Spec, time.Time{})
			return nil
		case core.TaskPause, core.TaskResume:
			if s.Spec.Labels[labelWhen] == "" {
				return core.Refusal("Cette tâche ne se lance qu'à la demande.")
			}
			if delete(s.Spec.Labels, labelOff); t == core.TaskPause {
				s.Spec.Labels[labelOff] = "1"
			}
			s.Spec.Labels[labelLast] = time.Now().UTC().Format(time.RFC3339)
			want(&s.Spec, 0)
			return nil
		}
		return core.Refusal("Action inconnue.")
	}, "")
}

func launch(spec *swarm.ServiceSpec, at time.Time) {
	want(spec, 1)
	spec.TaskTemplate.ForceUpdate++
	if !at.IsZero() {
		spec.Labels[labelLast] = at.UTC().Format(time.RFC3339)
	}
}

// Plan lance les tâches à l'heure. Il vit dans l'agent : un arrêt de
// l'application ne l'empêche pas de tourner. Seul le serveur qui dirige Swarm
// s'en charge, pour ne rien lancer deux fois.
func (r *Reader) Plan(ctx context.Context) {
	tick := time.NewTicker(taskEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := r.launchDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("lancer les tâches planifiées", "erreur", err)
		}
	}
}

func (r *Reader) launchDue(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil || !info.Info.Swarm.ControlAvailable {
		return err
	}
	list, err := r.docker.ServiceList(ctx, client.ServiceListOptions{Filters: client.Filters{}.Add("label", labelWhen)})
	if err != nil || len(list.Items) == 0 {
		return err
	}
	me, err := r.docker.NodeInspect(ctx, info.Info.Swarm.NodeID, client.NodeInspectOptions{})
	if err != nil {
		return err
	}
	if m := me.Node.ManagerStatus; m == nil || !m.Leader {
		return nil
	}
	for _, s := range list.Items {
		if s.Spec.Labels[labelOff] != "" || !isJob(s.Spec) {
			continue
		}
		at, err := core.NextRun(s.Spec.Labels[labelWhen], cmp.Or(s.Spec.Labels[labelZone], "UTC"), since(s))
		if err != nil || at == nil || at.After(now) {
			continue
		}
		if err := r.launchOne(ctx, s.ID, now, now.Sub(*at) > taskLate); err != nil {
			slog.Warn("lancer une tâche planifiée", "tâche", s.Spec.Name, "erreur", err)
		}
	}
	return nil
}

// launchOne lance une tâche, ou passe son tour si l'heure est loin : le serveur
// était arrêté. Une tâche encore en cours sera lancée dès sa fin.
func (r *Reader) launchOne(ctx context.Context, id string, now time.Time, missed bool) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	err := r.turnTask(ctx, id, func(s *swarm.Service) error {
		if missed {
			want(&s.Spec, 0)
			s.Spec.Labels[labelLast] = now.UTC().Format(time.RFC3339)
		} else {
			launch(&s.Spec, now)
		}
		return nil
	}, "")
	if errors.Is(err, errBusy) {
		return nil
	}
	return err
}
