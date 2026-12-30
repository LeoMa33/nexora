package swarm

import (
	"testing"
	"time"

	"github.com/moby/moby/api/types/swarm"

	"github.com/LeoMa33/nexora/internal/core"
)

func TestTask(t *testing.T) {
	spec := swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "sauvegarde", Labels: map[string]string{}}, TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{}}}
	o := core.TaskOrder{Name: "sauvegarde", Image: "alpine:3", Command: "echo 'a b'", Schedule: "30 3 * * *", Zone: "Europe/Paris", Retries: 1}
	if err := plan(&spec, o); err != nil {
		t.Fatal(err)
	}
	c := spec.TaskTemplate.ContainerSpec
	if len(c.Args) != 2 || c.Args[1] != "a b" || c.Command != nil {
		t.Errorf("%q %q", c.Command, c.Args)
	}
	if n := *spec.Mode.ReplicatedJob.TotalCompletions; n != 0 {
		t.Errorf("enregistrer une tâche l'a lancée %d fois", n)
	}
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	spec.Labels[labelLast] = now.Format(time.RFC3339)
	job := func(round uint64, at time.Duration, state swarm.TaskState, err string) swarm.Task {
		x := swarm.Task{JobIteration: &swarm.Version{Index: round}, Status: swarm.TaskStatus{State: state, Err: err, Timestamp: now.Add(at)}}
		x.CreatedAt = now.Add(at)
		return x
	}
	s := swarm.Service{Spec: spec, JobStatus: &swarm.JobStatus{JobIteration: swarm.Version{Index: 9}}}
	failed := []swarm.Task{job(3, -time.Hour, swarm.TaskStateComplete, ""), job(9, 0, swarm.TaskStateFailed, "task: non-zero exit (3)")}
	x := taskOf(s, failed, now.Add(time.Second))
	if len(x.Runs) != 2 || x.Runs[0].State != "running" || x.Runs[1].State != "done" {
		t.Errorf("un nouvel essai est attendu : %+v", x.Runs)
	}
	if x.Next == nil || x.Next.UTC().Format("02 15:04") != "11 02:30" || !x.Active || x.Retries != 1 {
		t.Errorf("%+v", x)
	}
	x = taskOf(s, append(failed, job(9, 15*time.Second, swarm.TaskStateFailed, "task: non-zero exit (3)")), now.Add(20*time.Second))
	if x.Runs[0].State != "failed" || x.Runs[0].End.Sub(x.Runs[0].At) != 15*time.Second || x.Runs[0].Reason != "Son programme s'est arrêté en erreur (code 3)" {
		t.Errorf("%+v", x.Runs[0])
	}
	// La commande d'une tâche qui remplace le programme de l'image le remplace toujours.
	c.Command, c.Args = []string{"/outil"}, nil
	if o.Command = "/outil --vite"; plan(&spec, o) != nil || len(c.Command) != 2 || c.Args != nil {
		t.Errorf("%q %q", c.Command, c.Args)
	}
	launch(&spec, now)
	if *spec.Mode.ReplicatedJob.TotalCompletions != 1 || spec.TaskTemplate.ForceUpdate != 1 {
		t.Error("la tâche n'est pas partie")
	}
}
