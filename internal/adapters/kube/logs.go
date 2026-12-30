package kube

import (
	"bufio"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

const maxLogPods = 12

// reading suit la lecture des logs d'un pod. Un conteneur qui redémarre ferme
// le flux : la lecture reprend alors là où elle s'est arrêtée.
type reading struct {
	busy bool
	upTo time.Time
}

// Logs mêle les logs des pods d'un service. Kubernetes ne distingue pas la
// sortie normale des erreurs.
func (r *Reader) Logs(ctx context.Context, id string, opts core.LogOptions, emit func(core.LogLine) error) error {
	s, l, err := r.find(id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		first error
		pods  = map[string]*reading{}
	)
	send := func(p *reading, line core.LogLine) error {
		mu.Lock()
		defer mu.Unlock()
		if !line.At.IsZero() && !line.At.After(p.upTo) {
			return first // déjà envoyée avant la reprise
		}
		if p.upTo = line.At; first == nil {
			first = emit(line)
		}
		return first
	}
	read := func(name string, p *reading, from time.Time) {
		o := &corev1.PodLogOptions{Container: l.container, Follow: opts.Follow, Timestamps: true}
		if from.IsZero() {
			o.TailLines = new(int64(opts.Tail))
		} else {
			o.SinceTime = new(metav1.NewTime(from))
		}
		// Un pod qui n'a pas démarré n'a rien écrit : son refus n'est pas une panne.
		if body, err := s.api.CoreV1().Pods(l.ns).GetLogs(name, o).Stream(ctx); err == nil {
			if copyLines(body, name, func(line core.LogLine) error { return send(p, line) }) != nil {
				cancel()
			}
			body.Close()
		}
		mu.Lock()
		p.busy = false
		mu.Unlock()
	}
	for {
		list, err := s.api.CoreV1().Pods(l.ns).List(ctx, metav1.ListOptions{LabelSelector: l.selector})
		if err != nil && !opts.Follow {
			return err
		}
		if err == nil {
			// Les plus récents d'abord : ce sont eux qui servent.
			slices.SortFunc(list.Items, func(a, b corev1.Pod) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
			mu.Lock()
			for _, pod := range list.Items[:min(len(list.Items), maxLogPods)] {
				p := pods[pod.Name]
				if p == nil {
					p = &reading{}
					pods[pod.Name] = p
				}
				if !p.busy {
					p.busy = true
					from := p.upTo
					wg.Go(func() { read(pod.Name, p, from) })
				}
			}
			mu.Unlock()
		}
		if !opts.Follow {
			wg.Wait()
			return first
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}

func copyLines(in io.Reader, pod string, send func(core.LogLine) error) error {
	lines := bufio.NewReaderSize(in, 64<<10)
	for {
		// Une ligne sans fin arrive en morceaux, plutôt que de remplir la mémoire.
		raw, _, err := lines.ReadLine()
		if err != nil {
			return nil
		}
		stamp, text, _ := strings.Cut(strings.TrimRight(string(raw), "\r"), " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			at, text = time.Time{}, string(raw)
		}
		if err := send(core.LogLine{At: at, Stream: "stdout", TaskID: pod, Text: text}); err != nil {
			return err
		}
	}
}
