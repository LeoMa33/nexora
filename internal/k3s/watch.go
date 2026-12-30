package k3s

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const settle = 45 * time.Second // laissé à un port pour répondre de nouveau

// answering dit quels ports du serveur acceptent une connexion, sur son adresse
// du réseau et non sur 127.0.0.1 : c'est par là que passent les visiteurs.
func answering(ctx context.Context, ports []int) []int {
	at := "127.0.0.1"
	if c, err := net.Dial("udp", "192.0.2.1:9"); err == nil { // n'envoie rien
		at, _, _ = net.SplitHostPort(c.LocalAddr().String())
		c.Close()
	}
	var mu sync.Mutex
	var all sync.WaitGroup
	out := []int{}
	for _, port := range ports {
		all.Go(func() {
			c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(at, strconv.Itoa(port)))
			if err != nil {
				return
			}
			c.Close()
			mu.Lock()
			defer mu.Unlock()
			out = append(out, port)
		})
	}
	all.Wait()
	slices.Sort(out)
	return out
}

// still vérifie que Kubernetes n'a coupé aucun port de Docker.
func still(ctx context.Context, before []int) error {
	for end := time.Now().Add(settle); ; {
		now := answering(ctx, before)
		lost := slices.DeleteFunc(slices.Clone(before), func(p int) bool { return slices.Contains(now, p) })
		if len(lost) == 0 {
			return nil
		}
		if time.Now().After(end) || ctx.Err() != nil {
			names := []string{}
			for _, p := range lost {
				names = append(names, strconv.Itoa(p))
			}
			return fmt.Errorf("avec Kubernetes, ces ports de vos services ne répondaient plus : %s", strings.Join(names, ", "))
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}
