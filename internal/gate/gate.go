// Package gate ouvre l'accès local : il écoute sur 127.0.0.1 et transmet à
// Nexora par un fichier socket. Swarm ne sait pas publier un port sur la seule
// adresse locale, un port publié serait visible depuis Internet.
package gate

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

func Run(ctx context.Context, listen, socket string) error {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	slog.Info("accès local ouvert", "adresse", listen)
	return serve(ctx, l, socket)
}

func serve(ctx context.Context, l net.Listener, socket string) error {
	for {
		in, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			slog.Warn("connexion refusée", "erreur", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go pass(in, "unix", socket)
	}
}

func pass(in net.Conn, network, target string) {
	defer in.Close()
	out, err := net.DialTimeout(network, target, 5*time.Second)
	if err != nil {
		slog.Warn("la cible ne répond pas", "cible", target, "erreur", err)
		return
	}
	defer out.Close()
	join(in, out)
}

// join relie deux connexions jusqu'à ce que les deux se taisent.
func join(in, out net.Conn) {
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = io.Copy(out, in); finish(out) })
	_, _ = io.Copy(in, out)
	finish(in)
	wg.Wait()
}

// finish annonce la fin de l'envoi sans couper la réponse.
func finish(c net.Conn) {
	if c, ok := c.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
}
