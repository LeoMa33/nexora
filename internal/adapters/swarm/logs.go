package swarm

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// maxLine évite qu'une ligne sans fin remplisse la mémoire.
const maxLine = 64 << 10

func (r *Reader) Logs(ctx context.Context, serviceID string, opts core.LogOptions, emit func(core.LogLine) error) error {
	svc, err := r.docker.ServiceInspect(ctx, serviceID, client.ServiceInspectOptions{})
	if errdefs.IsNotFound(err) || errdefs.IsUnavailable(err) {
		// Inconnu de Swarm, ou lu depuis un serveur qui ne dirige pas le cluster.
		return r.composeLogs(ctx, serviceID, opts, emit)
	} else if err != nil {
		return err
	}
	stream, err := r.docker.ServiceLogs(ctx, serviceID, client.ServiceLogsOptions{
		ShowStdout: true, ShowStderr: true, Timestamps: true, Details: true,
		Follow: opts.Follow, Tail: strconv.Itoa(opts.Tail),
	})
	if err != nil {
		return err
	}
	defer stream.Close()

	var mu sync.Mutex
	out := &lineWriter{stream: "stdout", mu: &mu, emit: emit}
	errs := &lineWriter{stream: "stderr", mu: &mu, emit: emit}
	if c := svc.Service.Spec.TaskTemplate.ContainerSpec; c != nil && c.TTY {
		_, err = io.Copy(out, stream)
	} else {
		_, err = stdcopy.StdCopy(out, errs, stream)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

type lineWriter struct {
	stream string
	mu     *sync.Mutex
	emit   func(core.LogLine) error
	buf    []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 && len(w.buf) < maxLine {
			return len(p), nil
		}
		line := w.buf
		if i >= 0 {
			line, w.buf = w.buf[:i], w.buf[i+1:]
		} else {
			w.buf = nil
		}
		w.mu.Lock()
		err := w.emit(parseLine(w.stream, string(line)))
		w.mu.Unlock()
		if err != nil {
			return 0, err
		}
	}
}

// parseLine lit « horodatage détails texte ». Les détails sont une suite
// clé=valeur séparée par des virgules, qui contient la réplique d'origine.
func parseLine(stream, line string) core.LogLine {
	out := core.LogLine{Stream: stream, Text: strings.TrimRight(line, "\r")}
	stamp, rest, ok := strings.Cut(out.Text, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if !ok || err != nil {
		return out
	}
	out.At, out.Text = at, rest
	details, text, ok := strings.Cut(rest, " ")
	if ok && strings.Contains(details, "com.docker.swarm.task.id=") {
		out.Text = text
		for pair := range strings.SplitSeq(details, ",") {
			if id, found := strings.CutPrefix(pair, "com.docker.swarm.task.id="); found {
				out.TaskID = id
			}
		}
	}
	return out
}
