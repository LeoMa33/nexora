package swarm

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/npm"
)

type npmAt struct {
	npm.API
	id string // conteneur
}

// npmOf trouve sur ce serveur le conteneur NPM d'un service.
func (r *Reader) npmOf(ctx context.Context, service, token string) (npmAt, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return npmAt{}, err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return npmAt{}, err
	}
	for _, c := range list.Items {
		if cmp.Or(c.Labels[labelService], composeID(info.Info.Swarm.NodeID, c.Labels)) == service && c.State == container.StateRunning && r.isNPM(ctx, c) {
			return npmAt{npm.API{Run: r.npmRun(c.ID), Token: token}, c.ID}, nil
		}
	}
	return npmAt{}, core.Refusal("Aucun Nginx Proxy Manager ne tourne pour ce service.")
}

func (r *Reader) npmRun(id string) npm.Run {
	return func(ctx context.Context, script string, input []byte) ([]byte, error) {
		made, err := r.docker.ExecCreate(ctx, id, client.ExecCreateOptions{
			AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: []string{"node", "-e", script},
		})
		if err != nil {
			return nil, err
		}
		run, err := r.docker.ExecAttach(ctx, made.ID, client.ExecAttachOptions{})
		if err != nil {
			return nil, err
		}
		defer run.Close()
		// La lecture ne suit pas le contexte : fermer la connexion l'interrompt.
		stop := context.AfterFunc(ctx, run.Close)
		defer stop()
		if _, err := run.Conn.Write(input); err != nil {
			return nil, err
		}
		if err := run.CloseWrite(); err != nil {
			return nil, err
		}
		var out, problem bytes.Buffer
		if _, err := stdcopy.StdCopy(&out, &problem, io.LimitReader(run.Reader, npm.Limit)); err != nil {
			return nil, cmp.Or(ctx.Err(), err)
		}
		if out.Len() == 0 {
			return nil, fmt.Errorf("NPM n'a rien répondu : %.300s", problem.String())
		}
		return out.Bytes(), nil
	}
}

// NPM ouvre l'API d'un NPM de ce serveur.
func (r *Reader) NPM(ctx context.Context, service, token string) (npm.API, error) {
	a, err := r.npmOf(ctx, service, token)
	return a.API, err
}

func (r *Reader) LoginNPM(ctx context.Context, service string, l core.NPMLogin) (core.NPMAccess, error) {
	a, err := r.npmOf(ctx, service, "")
	if err != nil {
		return core.NPMAccess{}, err
	}
	return a.Login(ctx, l)
}

func (r *Reader) Domains(ctx context.Context, service, token string) (core.NPMState, error) {
	a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return core.NPMState{}, err
	}
	return a.Domains(ctx)
}

// tune modifie NPM, puis fait relire ses redirections.
func (r *Reader) tune(ctx context.Context, service, token string, change func(npm.API) error) error {
	a, err := r.npmOf(ctx, service, token)
	if err != nil {
		return err
	}
	defer r.rereadNPM(a.id)
	return change(a.API)
}

func (r *Reader) SaveDomain(ctx context.Context, service string, o core.DomainOrder) error {
	return r.tune(ctx, service, o.Token, func(a npm.API) error { return a.Save(ctx, o) })
}

func (r *Reader) SwitchDomain(ctx context.Context, service, token string, id int, on bool) error {
	return r.tune(ctx, service, token, func(a npm.API) error { return a.Switch(ctx, id, on) })
}

func (r *Reader) DropDomain(ctx context.Context, service, token string, id int) error {
	return r.tune(ctx, service, token, func(a npm.API) error { return a.Drop(ctx, id) })
}

func (r *Reader) SplitDomain(ctx context.Context, service string, o core.SplitOrder) error {
	return r.tune(ctx, service, o.Token, func(a npm.API) error { return a.Split(ctx, o) })
}

// rereadNPM fait relire les redirections sans attendre.
func (r *Reader) rereadNPM(container string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.npm, container)
}
