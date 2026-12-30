package swarm

import (
	"bufio"
	"context"
	"sync/atomic"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/term"
)

const labelTask = "com.docker.swarm.task.id"

// OpenShell ouvre un terminal dans une réplique qui tourne sur ce serveur.
func (r *Reader) OpenShell(ctx context.Context, service, replica string, size core.TermSize) (core.Shell, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	for _, c := range list.Items {
		mine := c.Labels[labelService] == service && c.Labels[labelTask] == replica
		if c.Labels[labelService] == "" {
			mine = composeID(info.Info.Swarm.NodeID, c.Labels) == service && c.ID == replica
		}
		switch {
		case !mine || c.State != container.StateRunning:
		case c.Labels[labelStack] == ownStack:
			return nil, core.Refusal("Ce service fait marcher Nexora : aucun terminal ne s'y ouvre.")
		default:
			return r.shell(ctx, c.ID, size)
		}
	}
	return nil, core.Refusal("Cette réplique ne tourne plus. Choisissez-en une autre.")
}

type shell struct {
	r    *Reader
	exec string
	box  string // conteneur
	pid  string
	run  client.ExecAttachResult
	in   *bufio.Reader
	over atomic.Bool
}

func (r *Reader) shell(ctx context.Context, box string, size core.TermSize) (core.Shell, error) {
	at := client.ConsoleSize{Height: uint(size.Rows), Width: uint(size.Cols)}
	made, err := r.docker.ExecCreate(ctx, box, client.ExecCreateOptions{
		TTY: true, ConsoleSize: at, AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: term.Command,
	})
	if err != nil {
		return nil, err
	}
	run, err := r.docker.ExecAttach(ctx, made.ID, client.ExecAttachOptions{TTY: true, ConsoleSize: at})
	if err != nil {
		return nil, err
	}
	s := &shell{r: r, exec: made.ID, box: box, run: run, in: run.Reader}
	stop := context.AfterFunc(ctx, run.Close)
	defer stop()
	if s.pid, err = term.Greet(s.in); err != nil {
		run.Close()
		return nil, err
	}
	return s, nil
}

func (s *shell) Read(p []byte) (int, error) {
	n, err := s.in.Read(p)
	if err != nil {
		s.over.Store(true)
	}
	return n, err
}

func (s *shell) Write(p []byte) (int, error) { return s.run.Conn.Write(p) }

func (s *shell) Resize(size core.TermSize) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.r.docker.ExecResize(ctx, s.exec, client.ExecResizeOptions{Height: uint(size.Rows), Width: uint(size.Cols)})
	return err
}

// Close arrête le programme : Docker le laisserait tourner sans personne.
func (s *shell) Close() error {
	ended := s.over.Load()
	s.run.Close()
	if ended {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	made, err := s.r.docker.ExecCreate(ctx, s.box, client.ExecCreateOptions{Cmd: term.Reap(s.pid)})
	if err != nil {
		return err
	}
	_, err = s.r.docker.ExecStart(ctx, made.ID, client.ExecStartOptions{Detach: true})
	return err
}
