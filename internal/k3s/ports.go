package k3s

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/firewall"
)

// settings lit la configuration de K3s et la liste de ce qui y est coupé.
func settings(text []byte) (all map[string]any, off []string, err error) {
	if err := yaml.Unmarshal(text, &all); err != nil {
		return nil, nil, fmt.Errorf("lire la configuration de K3s : %w", err)
	}
	switch v := all["disable"].(type) {
	case string:
		off = []string{v}
	case []any:
		for _, x := range v {
			off = append(off, fmt.Sprint(x))
		}
	}
	return all, off, nil
}

// withPorts réécrit la configuration en ne changeant que les ports publics.
func withPorts(text []byte, p core.KubePorts) ([]byte, error) {
	all, off, err := settings(text)
	if err != nil || all == nil {
		return nil, errors.Join(errors.New("configuration de K3s vide ou illisible"), err)
	}
	for name, on := range map[string]bool{"servicelb": p.Balancer, "traefik": p.Traefik} {
		off = slices.DeleteFunc(off, func(x string) bool { return x == name })
		if !on {
			off = append(off, name)
		}
	}
	slices.Sort(off)
	if all["disable"] = off; len(off) == 0 {
		delete(all, "disable")
	}
	out, err := yaml.Marshal(all)
	return append([]byte(mark+" Il sera effacé si vous retirez Kubernetes depuis Nexora.\n"), out...), err
}

// open change les ports que Kubernetes peut prendre. K3s redémarre, pas les
// pods. S'il ne revient pas, l'ancienne configuration est remise.
func (h *host) open(ctx context.Context, p, now core.KubePorts) error {
	if p == now {
		return nil
	}
	if p.Traefik && !now.Traefik {
		for _, port := range []int{80, 443} {
			if slices.Contains(firewall.Listening(), port) {
				return core.Refusal("Le port " + strconv.Itoa(port) + " du serveur est déjà pris. Libérez-le avant d'activer Traefik : rien n'a été modifié.")
			}
		}
	}
	if now.Traefik && now.Balancer && !p.Balancer {
		// Traefik part d'abord : sans répartiteur, son adresse resterait bloquée.
		if err := h.open(ctx, core.KubePorts{Balancer: true}, now); err != nil {
			return err
		}
		if _, err := h.kubectl(ctx, nil, "-n", "kube-system", "wait", "--for=delete", "service/traefik", "--timeout=180s"); err != nil {
			return fmt.Errorf("retirer Traefik : %w", err)
		}
	}
	old, err := os.ReadFile(h.path(configFile))
	if err != nil {
		return err
	}
	next, err := withPorts(old, p)
	if err != nil {
		return err
	}
	if err = h.restart(ctx, next); err != nil {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
		defer cancel()
		return errors.Join(fmt.Errorf("K3s n'a pas accepté ce réglage, l'ancien est revenu : %w", err), h.restart(back, old))
	}
	return nil
}

func (h *host) restart(ctx context.Context, conf []byte) error {
	if err := os.WriteFile(h.path(configFile), conf, 0o600); err != nil {
		return err
	}
	if _, err := h.run(ctx, nil, "systemctl", "restart", "k3s"); err != nil {
		return errors.Join(err, h.journal(ctx))
	}
	return h.ready(ctx)
}
