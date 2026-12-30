package kube

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// markDemand marque une tâche sans horaire : Kubernetes en exige un.
	markDemand = "nexora.io/a-la-demande"
	never      = "0 0 1 1 *"
	maxRuns    = 10
)

var _ core.TaskKeeper = (*Reader)(nil)

func cronTask(c batchv1.CronJob, jobs []batchv1.Job, pods []corev1.Pod, now time.Time) *core.Task {
	t := &core.Task{Schedule: c.Spec.Schedule, Zone: "UTC", Active: c.Spec.Suspend == nil || !*c.Spec.Suspend, Runs: runsOf(jobs, pods)}
	if c.Spec.TimeZone != nil {
		t.Zone = *c.Spec.TimeZone
	}
	if c.Annotations[markDemand] != "" {
		t.Schedule, t.Active = "", false
	}
	t.Retries = 6 // la valeur de Kubernetes
	if n := c.Spec.JobTemplate.Spec.BackoffLimit; n != nil {
		t.Retries = int(*n)
	}
	x := mainContainer(c.Spec.JobTemplate.Spec.Template)
	t.Read(x.Command, x.Args)
	if t.Active {
		t.Next, _ = core.NextRun(t.Schedule, t.Zone, now)
	}
	return t
}

func jobTask(j batchv1.Job, pods []corev1.Pod) *core.Task {
	t := &core.Task{Zone: "UTC", Fixed: true, Runs: runsOf([]batchv1.Job{j}, pods)}
	x := mainContainer(j.Spec.Template)
	t.Read(x.Command, x.Args)
	return t
}

func runsOf(jobs []batchv1.Job, pods []corev1.Pod) []core.TaskRun {
	out := []core.TaskRun{}
	for _, j := range jobs {
		r := core.TaskRun{ID: j.Name, At: j.CreationTimestamp.Time, State: "running"}
		if j.Status.StartTime != nil {
			r.At = j.Status.StartTime.Time
		}
		for _, c := range j.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete:
				r.State, r.End = "done", c.LastTransitionTime.Time
			case batchv1.JobFailed:
				r.State, r.End, r.Reason = "failed", c.LastTransitionTime.Time, whyFailed(j, c, pods)
			}
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b core.TaskRun) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID)) })
	return out[:min(len(out), maxRuns)]
}

// whyFailed remonte à la fin du dernier essai : Kubernetes dit seulement que tous
// ont échoué.
func whyFailed(j batchv1.Job, c batchv1.JobCondition, pods []corev1.Pod) string {
	switch c.Reason {
	case batchv1.JobReasonDeadlineExceeded:
		return "La tâche a dépassé la durée permise"
	case batchv1.JobReasonBackoffLimitExceeded:
	default:
		return c.Message
	}
	var last *corev1.ContainerStateTerminated
	for _, p := range pods {
		if p.Namespace != j.Namespace || p.Labels[batchv1.JobNameLabel] != j.Name {
			continue
		}
		for _, x := range p.Status.ContainerStatuses {
			if e := x.State.Terminated; e != nil && e.ExitCode != 0 && (last == nil || last.FinishedAt.Before(&e.FinishedAt)) {
				last = e
			}
		}
	}
	if last == nil {
		return "Aucun de ses essais n'a réussi"
	}
	return core.Explain(fmt.Sprintf("exit code %d", last.ExitCode))
}

func (r *Reader) SaveTask(ctx context.Context, id string, o core.TaskOrder) (core.Created, error) {
	if err := o.Check(); err != nil {
		return core.Created{}, err
	}
	s, err := r.current()
	if err != nil {
		return core.Created{}, err
	}
	defer s.soon()
	ns := cmp.Or(o.Stack, "default")
	if id != "" {
		_, l, err := r.find(id)
		if err != nil {
			return core.Created{}, err
		}
		if l.kind != "CronJob" || place(l.ns, l.name) != o.FullName() {
			return core.Created{}, core.Refusal("Kubernetes ne sait pas modifier cette tâche.")
		}
		x, err := s.api.BatchV1().CronJobs(l.ns).Get(ctx, l.name, metav1.GetOptions{})
		if err != nil {
			return core.Created{}, refusalOf(err)
		}
		if err := s.plan(ctx, x, o); err != nil {
			return core.Created{}, err
		}
		_, err = s.api.BatchV1().CronJobs(l.ns).Update(ctx, x, update)
		return core.Created{ID: id}, refusalOf(err)
	}
	no := false
	tags := map[string]string{labelName: o.Name, labelInstance: o.Name}
	t := corev1.PodTemplateSpec{Spec: corev1.PodSpec{AutomountServiceAccountToken: &no, EnableServiceLinks: &no,
		Containers: []corev1.Container{{Name: o.Name, SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no}}}}}
	if o.From != "" {
		_, l, err := r.find(o.From)
		if err != nil {
			return core.Created{}, core.Refusal("Le service à reprendre n'existe plus dans Kubernetes.")
		}
		if l.ns != ns {
			return core.Created{}, core.Refusal("Dans Kubernetes, une tâche reprend les réglages d'un service du même espace de noms.")
		}
		t.Spec = borrowed(l)
	}
	t.Labels = owned(tags)
	made := undo{}
	if err := s.space(ctx, ns, &made); err != nil {
		return core.Created{}, refusalOf(err)
	}
	x := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: o.Name, Namespace: ns, Labels: owned(tags)}, Spec: batchv1.CronJobSpec{
		ConcurrencyPolicy: batchv1.ForbidConcurrent, SuccessfulJobsHistoryLimit: new(int32(5)), FailedJobsHistoryLimit: new(int32(5)),
		StartingDeadlineSeconds: new(int64(3600)),
		JobTemplate:             batchv1.JobTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: owned(tags)}, Spec: batchv1.JobSpec{Template: t}},
	}}
	if err = s.plan(ctx, x, o); err == nil {
		x, err = s.api.BatchV1().CronJobs(ns).Create(ctx, x, create)
	}
	if err != nil {
		made.run(ctx)
		if apierrors.IsAlreadyExists(err) {
			return core.Created{}, core.Refusal("Une tâche porte déjà le nom " + place(ns, o.Name) + ".")
		}
		return core.Created{}, refusalOf(err)
	}
	return core.Created{ID: idOf(x.UID)}, nil
}

// borrowed copie le conteneur principal d'un service, avec ses variables et ses
// volumes. Les autres conteneurs ne s'arrêteraient jamais.
func borrowed(l load) corev1.PodSpec {
	p := *l.template.Spec.DeepCopy()
	main := mainContainer(l.template)
	c := *main.DeepCopy()
	c.LivenessProbe, c.ReadinessProbe, c.StartupProbe, c.Lifecycle, c.Ports = nil, nil, nil, nil, nil
	kept := []corev1.Volume{}
	for _, m := range c.VolumeMounts {
		if slices.ContainsFunc(kept, func(v corev1.Volume) bool { return v.Name == m.Name }) {
			continue
		}
		if i := slices.IndexFunc(p.Volumes, func(v corev1.Volume) bool { return v.Name == m.Name }); i >= 0 {
			kept = append(kept, p.Volumes[i])
		} else {
			// Le volume propre à la première réplique d'un service à identité fixe.
			kept = append(kept, corev1.Volume{Name: m.Name, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: m.Name + "-" + l.name + "-0"}}})
		}
	}
	p.Containers, p.InitContainers, p.Volumes = []corev1.Container{c}, nil, kept
	p.Hostname, p.Subdomain, p.HostNetwork, p.NodeName = "", "", false, ""
	p.TopologySpreadConstraints, p.TerminationGracePeriodSeconds = nil, nil
	return p
}

// plan pose les réglages d'une tâche.
func (s *session) plan(ctx context.Context, x *batchv1.CronJob, o core.TaskOrder) error {
	args, err := o.Args()
	if err != nil {
		return err
	}
	job := &x.Spec.JobTemplate.Spec
	c := pick(&job.Template)
	if c.Image != o.Image {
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
	job.BackoffLimit, job.Template.Spec.RestartPolicy = new(int32(o.Retries)), corev1.RestartPolicyNever
	if x.Annotations == nil {
		x.Annotations = map[string]string{}
	}
	if o.Schedule == "" {
		x.Annotations[markDemand] = "1"
		x.Spec.Schedule, x.Spec.TimeZone, x.Spec.Suspend = never, nil, new(true)
	} else {
		if x.Spec.Suspend == nil || x.Annotations[markDemand] != "" {
			x.Spec.Suspend = new(false)
		}
		delete(x.Annotations, markDemand)
		x.Spec.Schedule, x.Spec.TimeZone = o.Schedule, new(cmp.Or(o.Zone, "UTC"))
	}
	if o.Auth == nil {
		return nil
	}
	name, err := s.pullSecret(ctx, x.Namespace, *o.Auth)
	if err != nil {
		return refusalOf(err)
	}
	pod := &job.Template.Spec
	if !slices.ContainsFunc(pod.ImagePullSecrets, func(r corev1.LocalObjectReference) bool { return r.Name == name }) {
		pod.ImagePullSecrets = append(pod.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	return nil
}

func (r *Reader) TurnTask(ctx context.Context, id string, turn core.TaskTurn) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	if l.kind != "CronJob" {
		return core.Refusal("Kubernetes ne sait pas relancer un travail unique. Créez une tâche à la demande.")
	}
	defer s.soon()
	api := s.api.BatchV1()
	x, err := api.CronJobs(l.ns).Get(ctx, l.name, metav1.GetOptions{})
	if err != nil {
		return refusalOf(err)
	}
	switch turn {
	case core.TaskRunNow:
		if len(x.Status.Active) > 0 {
			return core.Refusal("Cette tâche est en train de tourner. Attendez sa fin.")
		}
		notes := map[string]string{"cronjob.kubernetes.io/instantiate": "manual"}
		for k, v := range x.Spec.JobTemplate.Annotations {
			notes[k] = v
		}
		_, err = api.Jobs(l.ns).Create(ctx, &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
			Name: l.name[:min(len(l.name), 48)] + "-" + strconv.FormatInt(time.Now().Unix(), 36), Namespace: l.ns, Labels: x.Spec.JobTemplate.Labels, Annotations: notes,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(x, batchv1.SchemeGroupVersion.WithKind("CronJob"))},
		}, Spec: x.Spec.JobTemplate.Spec}, create)
		return refusalOf(err)
	case core.TaskPause, core.TaskResume:
		if x.Annotations[markDemand] != "" {
			return core.Refusal("Cette tâche ne se lance qu'à la demande.")
		}
		x.Spec.Suspend = new(turn == core.TaskPause)
		_, err = api.CronJobs(l.ns).Update(ctx, x, update)
		return refusalOf(err)
	}
	return core.Refusal("Action inconnue.")
}
