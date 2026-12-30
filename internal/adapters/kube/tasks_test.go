package kube

import (
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRuns(t *testing.T) {
	at := func(s int) metav1.Time { return metav1.NewTime(time.Unix(int64(s), 0)) }
	job := func(name string, start int, c ...batchv1.JobCondition) batchv1.Job {
		return batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "club"}, Status: batchv1.JobStatus{StartTime: new(at(start)), Conditions: c}}
	}
	failed := batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonBackoffLimitExceeded, LastTransitionTime: at(30)}
	pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "club", Labels: map[string]string{batchv1.JobNameLabel: "b"}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137}}}}}}
	runs := runsOf([]batchv1.Job{
		job("a", 1, batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: at(5)}),
		job("b", 20, failed), job("c", 40)}, []corev1.Pod{pod})
	if len(runs) != 3 || runs[0].State != "running" || runs[2].State != "done" || runs[1].Reason != "Arrêté de force (code 137), souvent faute de mémoire" {
		t.Errorf("%+v", runs)
	}
}
