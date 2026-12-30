package core

import "time"

const (
	// recentFailure : un échec plus ancien n'explique plus l'état actuel.
	recentFailure = 10 * time.Minute
	// settled : une réplique qui tient ce temps après des échecs est repartie.
	settled = time.Minute
)

// Replicas décrit les répliques d'un service au moment de la lecture.
type Replicas struct {
	Desired, Running, Completed int
	Updating, Job               bool
	// Launching compte les répliques en préparation, sans erreur.
	Launching int
	// Failures contient la date des échecs, LastStart celle du dernier démarrage.
	Failures  []time.Time
	LastStart time.Time
}

// Evaluate résume l'état d'un service à partir de ses répliques.
func (r Replicas) Evaluate(now time.Time) ServiceState {
	failures := 0
	for _, at := range r.Failures {
		if now.Sub(at) < recentFailure {
			failures++
		}
	}
	switch {
	case r.Job && r.Running > 0:
		return StateOK
	case r.Job && r.Completed >= r.Desired && r.Completed > 0:
		return StateDone
	case r.Desired == 0:
		return StateStopped
	case r.Updating:
		return StateUpdating
	case r.Running >= r.Desired && failures >= 2 && now.Sub(r.LastStart) < settled:
		// Il tourne à cet instant, mais il redémarre en boucle.
		return StateDegraded
	case r.Running >= r.Desired:
		return StateOK
	case failures == 0 && r.Launching > 0 && r.Running+r.Launching >= r.Desired:
		return StateStarting
	case r.Running == 0:
		return StateDown
	default:
		return StateDegraded
	}
}

// IsRecent dit si un échec peut encore expliquer l'état actuel.
func IsRecent(at, now time.Time) bool { return now.Sub(at) < recentFailure }
