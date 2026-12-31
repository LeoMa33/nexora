// Nexora : une seule image, plusieurs rôles.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/LeoMa33/nexora/internal/adapters/fleet"
	"github.com/LeoMa33/nexora/internal/adapters/kube"
	"github.com/LeoMa33/nexora/internal/adapters/remote"
	"github.com/LeoMa33/nexora/internal/adapters/swarm"
	"github.com/LeoMa33/nexora/internal/agent"
	"github.com/LeoMa33/nexora/internal/alert"
	"github.com/LeoMa33/nexora/internal/api"
	"github.com/LeoMa33/nexora/internal/auth"
	"github.com/LeoMa33/nexora/internal/backup"
	"github.com/LeoMa33/nexora/internal/charts"
	"github.com/LeoMa33/nexora/internal/clustercopy"
	"github.com/LeoMa33/nexora/internal/composefile"
	"github.com/LeoMa33/nexora/internal/discord"
	"github.com/LeoMa33/nexora/internal/duty"
	"github.com/LeoMa33/nexora/internal/engine"
	"github.com/LeoMa33/nexora/internal/firewall"
	"github.com/LeoMa33/nexora/internal/flaws"
	"github.com/LeoMa33/nexora/internal/gate"
	"github.com/LeoMa33/nexora/internal/gitwatch"
	"github.com/LeoMa33/nexora/internal/history"
	"github.com/LeoMa33/nexora/internal/install"
	"github.com/LeoMa33/nexora/internal/k3s"
	"github.com/LeoMa33/nexora/internal/kubelink"
	"github.com/LeoMa33/nexora/internal/mirror"
	"github.com/LeoMa33/nexora/internal/pki"
	"github.com/LeoMa33/nexora/internal/probe"
	"github.com/LeoMa33/nexora/internal/pulse"
	"github.com/LeoMa33/nexora/internal/registry"
	"github.com/LeoMa33/nexora/internal/sealing"
	"github.com/LeoMa33/nexora/internal/state"
	"github.com/LeoMa33/nexora/internal/store"
	"github.com/LeoMa33/nexora/internal/tidy"
	"github.com/LeoMa33/nexora/internal/vault"
	"github.com/LeoMa33/nexora/web"
)

// version est fixée à la construction de l'image.
var version = "dev"

const usage = `Nexora %s

  nexora install         installe Nexora dans Swarm, ou le met à jour
  nexora uninstall       retire Nexora et garde ses données
  nexora reset-account   supprime le compte, pour en créer un nouveau

Rôles lancés par Nexora : server, agent, gate, relay, versions, registry, registry-size, registry-drop, flaws, vault, tidy, cluster-copy, compose-file, discord, host, firewall, traffic, k3s, k3s-fetch
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Erreur :", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Printf(usage, version)
		return nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "install":
		var o install.Options
		flags.StringVar(&o.Image, "image", "", "image à installer (par défaut, celle de cette commande)")
		flags.IntVar(&o.Port, "port", 0, "port local sur le serveur (7600 par défaut)")
		flags.StringVar(&o.Hosts, "hosts", "", "noms de domaine acceptés en plus de localhost, séparés par des virgules")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return install.Run(ctx, o, os.Stdout)
	case "uninstall":
		return install.Remove(ctx, os.Stdout)
	case "reset-account":
		return resetAccount(ctx)
	case "server":
		return runServer(ctx)
	case "agent":
		return runAgent(ctx)
	case "gate":
		listen := flags.String("listen", "127.0.0.1:7600", "adresse locale")
		socket := flags.String("socket", install.Socket, "fichier socket de Nexora")
		local := flags.String("local", "", "dossier des accès locaux")
		out := flags.String("out", "", "dossier du passage vers Kubernetes")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *local != "" {
			go gate.Local(ctx, *local)
		}
		if *out != "" {
			go func() {
				if err := gate.Out(ctx, *out); err != nil {
					slog.Error("passage vers Kubernetes", "erreur", err)
				}
			}()
		}
		return gate.Run(ctx, *listen, *socket)
	case "relay", "relay-check":
		dir := flags.String("dir", "", "dossier des accès locaux")
		port := flags.Int("port", 0, "port ouvert sur le serveur")
		at := flags.String("at", "", "adresse privée du serveur où l'ouvrir, au lieu de 127.0.0.1")
		target := flags.String("target", "", "service à joindre")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if args[0] == "relay" {
			return gate.Relay(ctx, *dir, gate.Door{At: *at, Port: *port}, *target)
		}
		return gate.Check(ctx, *dir, gate.Door{At: *at, Port: *port}, *target)
	case "traffic":
		return probe.Run(ctx, os.Stdout)
	case "versions":
		return registry.Serve(ctx, os.Stdin, os.Stdout)
	case "image":
		return registry.ServeFacts(ctx, os.Stdin, os.Stdout)
	case "charts":
		return charts.Serve(ctx, os.Stdin, os.Stdout)
	case "registry":
		return registry.ServeShelf(ctx, os.Stdin, os.Stdout)
	case "registry-size":
		if len(args) != 2 {
			return errors.New("indiquez le dossier du registre")
		}
		return registry.ServeMeasure(args[1], os.Stdin, os.Stdout)
	case "registry-drop":
		if len(args) != 2 {
			return errors.New("indiquez le dossier du registre")
		}
		return registry.DropNames(args[1], os.Stdin)
	case "flaws":
		return flaws.Serve(args[1:], os.Stdin, os.Stdout)
	case "vault":
		return vault.Serve(ctx, os.Stdin, os.Stdout)
	case "mirror":
		return mirror.Serve(args[1:], os.Stdout)
	case "seal":
		if len(args) != 2 {
			return errors.New("indiquez une clé")
		}
		return sealing.Serve(args[1], os.Stdout)
	case "pulse":
		return pulse.Serve(ctx, os.Stdin, os.Stdout)
	case "git":
		return gitwatch.Serve(ctx, os.Stdin, os.Stdout)
	case "discord":
		return discord.Serve(ctx, os.Stdin, os.Stdout)
	case "cluster-copy":
		return clustercopy.Run(clustercopy.From, clustercopy.To, slices.Contains(args, "make"), time.Now(), os.Stdout)
	case "compose-file":
		return composefile.Serve(args[1:], os.Stdin, os.Stdout)
	case "host":
		return firewall.Run(ctx)
	case "firewall":
		if len(args) != 2 {
			return errors.New("indiquez une commande")
		}
		return firewall.Serve(args[1], os.Stdin, os.Stdout)
	case "k3s-fetch":
		return k3s.Fetch(ctx, k3s.Inside)
	case "k3s":
		if len(args) != 2 {
			return errors.New("indiquez une action")
		}
		return k3s.Serve(ctx, args[1], os.Stdin, os.Stdout)
	case "engine":
		if len(args) != 2 {
			return errors.New("indiquez une action")
		}
		return engine.Serve(ctx, args[1], os.Stdin, os.Stdout)
	case "tidy":
		if len(args) != 3 {
			return errors.New("indiquez la stack et le service")
		}
		return tidy.Run(tidy.Dir, args[1], args[2])
	case "health":
		return health(ctx)
	case "openapi":
		doc, err := api.OpenAPI()
		if err == nil {
			_, err = os.Stdout.Write(doc)
		}
		return err
	default:
		return fmt.Errorf("commande inconnue : %s", args[0])
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func runAgent(ctx context.Context) error {
	conf, err := pki.AgentConfig(env("NEXORA_TLS", "/run/secrets/tls"))
	if err != nil {
		return err
	}
	reader, err := swarm.New()
	if err != nil {
		return err
	}
	all := fleet.New(reader, kube.New(env("NEXORA_OUT", gate.OutDir)))
	a := agent.New(all)
	go a.Run(ctx)
	go reader.Keep(ctx)
	go reader.Plan(ctx)
	reader.Mend(ctx)
	go reader.Guard(ctx)
	defer all.Settle()
	srv := &http.Server{Addr: env("NEXORA_LISTEN", ":7601"), Handler: a.Handler(), TLSConfig: conf, ReadHeaderTimeout: 5 * time.Second}
	slog.Info("agent prêt", "adresse", srv.Addr, "version", version)
	return serve(ctx, srv, func() error { return srv.ListenAndServeTLS("", "") })
}

func runServer(ctx context.Context) error {
	key, err := os.ReadFile(env("NEXORA_KEY", "/run/secrets/key"))
	if err != nil {
		return fmt.Errorf("lire la clé de chiffrement : %w", err)
	}
	seal, err := auth.NewSealer(key)
	if err != nil {
		return err
	}
	conf, err := pki.ServerConfig(env("NEXORA_TLS", "/run/secrets/tls"))
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, env("NEXORA_DATA", install.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()

	accounts := auth.New(st, seal)
	if exists, err := accounts.HasAccount(ctx); err != nil {
		return err
	} else if !exists {
		slog.Info(install.SetupMarker + accounts.SetupCode())
	}

	infra := state.New(lookup(env("NEXORA_AGENTS", "tasks.nexora_agent:7601")), func(addr string) state.Peer { return remote.New(addr, conf) })
	go infra.Run(ctx)
	alerts := &alert.Keeper{Store: st, Seal: seal, Infra: infra}
	go alerts.Run(ctx)
	backups := &backup.Keeper{Store: st, Seal: seal, Infra: infra, Record: accounts.Record, Alert: alerts.Backup}
	go backups.Run(ctx)
	book := &registry.Book{Store: st, Seal: seal}
	git := &gitwatch.Keeper{Store: st, Seal: seal, Infra: infra, For: book.For, Alert: alerts.Deploy, Record: accounts.Record}
	go git.Loop(ctx)
	beat := &pulse.Keeper{Store: st, Seal: seal, Infra: infra}
	go beat.Loop(ctx)
	scans := &flaws.Keeper{Store: st, Infra: infra, Accounts: book}
	go scans.Run(ctx)
	cluster := &kubelink.Keeper{Store: st, Seal: seal, Infra: infra}
	go cluster.Run(ctx)
	past := &history.Keeper{Store: st, Infra: infra}
	go past.Run(ctx)
	duties := &duty.Keeper{Store: st, Infra: infra, Scans: scans, Alert: alerts.Duty, Record: accounts.Record}
	go duties.Loop(ctx)

	var hosts []string
	for h := range strings.SplitSeq(os.Getenv("NEXORA_HOSTS"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	handler := (&api.Server{Auth: accounts, Registries: book, State: infra, Backups: backups, Flaws: scans, Kube: cluster, Alerts: alerts, History: past, Duties: duties, Git: git, Pulse: beat, Logos: &api.Logos{Store: st.Queries}, Ignored: &api.Ignored{Store: st.Queries}, Web: web.Files(), Version: version, Hosts: hosts}).Handler()
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute,
		// Les flux ouverts s'arrêtent avec le serveur.
		BaseContext: func(net.Listener) context.Context { return ctx }}

	l, err := listen(ctx)
	if err != nil {
		return err
	}
	slog.Info("serveur prêt", "adresse", l.Addr().String(), "version", version)
	return serve(ctx, srv, func() error { return srv.Serve(l) })
}

// listen ouvre le fichier socket partagé avec l'accès local, ou une adresse
// réseau quand NEXORA_LISTEN est fixé (développement).
func listen(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	if addr := os.Getenv("NEXORA_LISTEN"); addr != "" {
		return lc.Listen(ctx, "tcp", addr)
	}
	path := env("NEXORA_SOCKET", install.Socket)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, 0o600)
}

func serve(ctx context.Context, srv *http.Server, start func() error) error {
	failed := make(chan error, 1)
	go func() { failed <- start() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	bye, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(bye) != nil {
		return srv.Close()
	}
	return nil
}

// lookup trouve les agents : le nom « tasks.<service> » de Swarm donne
// l'adresse de chaque réplique.
func lookup(target string) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(ips))
		for _, ip := range ips {
			out = append(out, net.JoinHostPort(ip, port))
		}
		return out, nil
	}
}

func health(ctx context.Context) error {
	path := env("NEXORA_SOCKET", install.Socket)
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/health", nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return errors.New(res.Status)
	}
	return nil
}

func resetAccount(ctx context.Context) error {
	st, err := store.Open(ctx, env("NEXORA_DATA", install.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	if err := auth.Reset(ctx, st); err != nil {
		return err
	}
	fmt.Println("Le compte est supprimé.")
	fmt.Println("Relancez Nexora pour obtenir un nouveau code : docker service update --force nexora_serveur")
	return nil
}
