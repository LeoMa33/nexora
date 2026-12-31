package swarm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/hostprog"
)

var _ core.FirewallKeeper = (*Reader)(nil)

const errNoFirewall = core.Refusal("Le pare-feu n'est pas activé sur ce serveur.")

func (r *Reader) Firewall(ctx context.Context) (core.Firewall, error) {
	off := core.Firewall{Ports: []core.OpenPort{}, Closed: []core.PortRef{}, Interfaces: []string{}}
	image, there, err := hostprog.Running(ctx, r.docker)
	if err != nil || !there {
		return off, err
	}
	if image == "" {
		off.Problem = "Le programme du pare-feu est arrêté. Réactivez le pare-feu."
		return off, nil
	}
	return hostprog.Run(ctx, r.docker, "status", nil)
}

func (r *Reader) TurnFirewall(ctx context.Context, a core.FirewallAction, o core.FirewallOrder) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	return r.turnFirewall(ctx, a, o)
}

func (r *Reader) turnFirewall(ctx context.Context, a core.FirewallAction, o core.FirewallOrder) error {
	switch a {
	case core.FirewallOn:
		image, err := r.ownImage(ctx)
		if err != nil {
			return err
		}
		if err := hostprog.Start(ctx, r.docker, image); err != nil {
			return err
		}
		// Un noyau sans nftables se découvre ici, avant de rien promettre.
		if _, err := hostprog.Run(ctx, r.docker, "clear", nil); err != nil {
			return errors.Join(err, hostprog.Stop(context.WithoutCancel(ctx), r.docker))
		}
		return nil
	case core.FirewallOff:
		if n := len(r.Cuts()); n > 0 {
			return core.Refusal(fmt.Sprintf("Le pare-feu coupe l'accès à Internet de %d service(s). Rendez-leur cet accès avant de le désactiver.", n))
		}
		return hostprog.Stop(ctx, r.docker)
	case core.FirewallSet, core.FirewallKeep:
		image, _, err := hostprog.Running(ctx, r.docker)
		if err != nil {
			return err
		}
		if image == "" {
			return errNoFirewall
		}
		_, err = hostprog.Run(ctx, r.docker, string(a), o)
		return err
	}
	return core.Refusal("Action inconnue.")
}

// renewHost met le programme hôte à la version de cet agent.
func (r *Reader) renewHost(ctx context.Context) {
	image, there, err := hostprog.Running(ctx, r.docker)
	if err != nil || !there {
		return
	}
	own, err := r.ownImage(ctx)
	if err == nil && own != image {
		err = hostprog.Start(ctx, r.docker, own)
	}
	if err != nil {
		slog.Error("mettre à jour le pare-feu", "erreur", err)
	}
}
