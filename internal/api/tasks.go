package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/duty"
)

// TaskEdit est une tâche telle qu'on l'écrit à l'écran.
type TaskEdit struct {
	Name     string `json:"name" minLength:"1" maxLength:"63"`
	Stack    string `json:"stack" maxLength:"63"`
	Kube     bool   `json:"kube"`
	From     string `json:"from,omitempty" pattern:"^[a-z0-9]{0,64}$"`
	Image    string `json:"image" minLength:"1" maxLength:"400"`
	Command  string `json:"command" maxLength:"4000"`
	Shell    bool   `json:"shell"`
	Schedule string `json:"schedule" maxLength:"100"`
	Zone     string `json:"zone" maxLength:"60"`
	Retries  int    `json:"retries" minimum:"0" maximum:"10"`
	Keep     bool   `json:"keep,omitempty"`
}

var turns = map[core.TaskTurn]string{core.TaskRunNow: "Tâche lancée", core.TaskPause: "Tâche suspendue", core.TaskResume: "Tâche reprise"}

func (s *Server) taskRoutes(api huma.API) {
	const goneTask = "Cette tâche n'existe plus."
	type createIn struct{ Body TaskEdit }
	type updateIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body TaskEdit
	}
	save := func(ctx context.Context, id string, b TaskEdit, action string) (*body[core.Created], error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		o := core.TaskOrder{Name: b.Name, Stack: b.Stack, Kube: b.Kube, From: b.From, Image: b.Image, Command: b.Command, Shell: b.Shell,
			Schedule: b.Schedule, Zone: b.Zone, Retries: b.Retries, Keep: b.Keep && id != ""}
		if err := o.Check(); err != nil {
			return nil, refused(err, "", action, o.FullName())
		}
		auth, err := s.Registries.For(ctx, b.Image)
		if err != nil {
			return nil, refused(err, "", action, o.FullName())
		}
		o.Auth = auth
		made, err := s.State.SaveTask(ctx, id, o)
		if err != nil {
			return nil, refused(err, goneTask, action, o.FullName())
		}
		s.Auth.Record(context.WithoutCancel(ctx), action, o.FullName()+", "+b.Image)
		return &body[core.Created]{made}, nil
	}
	huma.Register(api, route("task-create", "POST", "/api/tasks", "Créer une tâche"),
		func(ctx context.Context, in *createIn) (*body[core.Created], error) {
			return save(ctx, "", in.Body, "Tâche créée")
		})
	huma.Register(api, route("task-update", "PUT", "/api/tasks/{id}", "Modifier une tâche"),
		func(ctx context.Context, in *updateIn) (*body[core.Created], error) {
			return save(ctx, in.ID, in.Body, "Tâche modifiée")
		})
	huma.Register(api, route("task-turn", "POST", "/api/tasks/{id}/{turn}", "Lancer, suspendre ou reprendre une tâche"),
		func(ctx context.Context, in *struct {
			ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
			Turn string `path:"turn" enum:"run,pause,resume"`
		}) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			turn, name := core.TaskTurn(in.Turn), s.serviceName(in.ID)
			if err := s.State.TurnTask(ctx, in.ID, turn); err != nil {
				return nil, refused(err, goneTask, turns[turn], name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), turns[turn], name)
			return &none{}, nil
		})

	names := map[duty.Kind]string{duty.Sweep: "nettoyage du registre", duty.Scan: "recherche de failles", duty.Disk: "nettoyage du disque"}
	type dutyIn struct {
		Kind string `path:"kind" enum:"disk,sweep,scan"`
	}
	huma.Register(api, route("duties", "GET", "/api/duties", "Entretien que Nexora fait seul"),
		func(ctx context.Context, _ *struct{}) (*body[[]duty.Duty], error) {
			list, err := s.Duties.List(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &body[[]duty.Duty]{list}, nil
		})
	huma.Register(api, route("duty-set", "PUT", "/api/duties/{kind}", "Régler un entretien"),
		func(ctx context.Context, in *struct {
			Kind string `path:"kind" enum:"disk,sweep,scan"`
			Body duty.Chore
		}) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			kind := duty.Kind(in.Kind)
			if err := s.Duties.Set(ctx, kind, in.Body); err != nil {
				return nil, refused(err, "", "Entretien réglé", names[kind])
			}
			state := "inactif"
			if in.Body.On {
				state = "actif"
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Entretien réglé", names[kind]+", "+state)
			return &none{}, nil
		})
	huma.Register(api, route("duty-run", "POST", "/api/duties/{kind}/run", "Lancer un entretien tout de suite"),
		func(ctx context.Context, in *dutyIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.Duties.Run(ctx, duty.Kind(in.Kind)); err != nil {
				return nil, refused(err, "", "Entretien lancé", in.Kind)
			}
			return &none{}, nil
		})
}
