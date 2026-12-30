// Package install pose Nexora dans Swarm, ou le met à jour. C'est la seule
// commande qui écrit dans Docker, et elle est lancée à la main.
package install

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/gate"
	"github.com/LeoMa33/nexora/internal/hostprog"
	"github.com/LeoMa33/nexora/internal/pki"
)

const (
	stack       = "nexora"
	labelStack  = "com.docker.stack.namespace"
	labelImage  = "com.docker.stack.image"
	network     = "nexora_interne"
	volData     = "nexora_donnees"
	volSocket   = "nexora_acces"
	volLocal    = "nexora_local"
	volOut      = "nexora_sortie"
	localPrefix = "nexora_local_" // relais ouverts depuis Nexora
	secretKey   = "nexora_cle"
	secretAgent = "nexora_tls_agent"
	secretSrv   = "nexora_tls_serveur"
	runAs       = "10001:10001"
	Socket      = "/run/nexora/nexora.sock"
	DataDir     = "/var/lib/nexora"
	AgentPort   = 7601
	waitLimit   = 2 * time.Minute
)

// SetupMarker précède le code d'installation dans les logs du serveur.
const SetupMarker = "code d'installation : "

type Options struct {
	Image string
	Port  int
	Hosts string
}

type installer struct {
	docker *client.Client
	out    io.Writer
}

func connect(ctx context.Context, out io.Writer) (*installer, string, error) {
	docker, err := client.New(client.FromEnv)
	if err != nil {
		return nil, "", err
	}
	info, err := docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, "", fmt.Errorf("Docker ne répond pas, ajoutez « -v /var/run/docker.sock:/var/run/docker.sock » à la commande : %w", err)
	}
	if !info.Info.Swarm.ControlAvailable {
		return nil, "", errors.New("ce serveur n'est pas un manager Swarm. Lancez la commande sur un manager, ou créez le cluster avec « docker swarm init »")
	}
	return &installer{docker, out}, info.Info.Swarm.NodeID, nil
}

func (i *installer) say(format string, a ...any) { fmt.Fprintf(i.out, format+"\n", a...) }

// Run installe Nexora. Relancée, elle met à jour les services sans toucher
// aux données, aux clés ni aux certificats.
func Run(ctx context.Context, opts Options, out io.Writer) error {
	i, node, err := connect(ctx, out)
	if err != nil {
		return err
	}
	if opts.Image == "" {
		if opts.Image, err = i.ownImage(ctx); err != nil {
			return err
		}
	}
	if opts.Image, err = i.pin(ctx, opts.Image); err != nil {
		return err
	}
	netID, err := i.network(ctx)
	if err != nil {
		return err
	}
	secrets, err := i.secrets(ctx)
	if err != nil {
		return err
	}
	previous, err := i.services(ctx)
	if err != nil {
		return err
	}
	// Les données du serveur sont sur une machine : il y reste après une mise à jour.
	if p := previous["nexora_serveur"].Spec.TaskTemplate.Placement; p != nil {
		for _, c := range p.Constraints {
			if id, ok := strings.CutPrefix(c, "node.id=="); ok {
				node = id
			}
		}
	}
	if old := previous["nexora_acces"].Spec.TaskTemplate.ContainerSpec; old != nil && opts.Port == 0 {
		opts.Port = portOf(old.Args)
	}
	if opts.Port == 0 {
		opts.Port = 7600
	}
	if old := previous["nexora_serveur"].Spec.TaskTemplate.ContainerSpec; old != nil && opts.Hosts == "" {
		for _, e := range old.Env {
			if v, ok := strings.CutPrefix(e, "NEXORA_HOSTS="); ok {
				opts.Hosts = v
			}
		}
	}

	started := time.Now()
	for _, spec := range specs(opts, node, netID, secrets) {
		if err := i.apply(ctx, spec, previous[spec.Name]); err != nil {
			return err
		}
	}
	for name, old := range previous {
		if !strings.HasPrefix(name, localPrefix) || old.Spec.TaskTemplate.ContainerSpec == nil {
			continue
		}
		spec := old.Spec
		spec.TaskTemplate.ContainerSpec.Image = opts.Image
		if err := i.apply(ctx, spec, old); err != nil {
			return err
		}
	}
	if err := i.wait(ctx); err != nil {
		return err
	}

	i.say("")
	if len(previous) > 0 {
		i.say("Nexora est à jour.")
	} else {
		i.say("Nexora est installé.")
	}
	i.say("")
	i.say("Depuis votre ordinateur, ouvrez la passerelle :")
	i.say("  ssh -N -L %d:127.0.0.1:%d <utilisateur>@<votre-serveur>", opts.Port, opts.Port)
	i.say("Puis ouvrez http://localhost:%d", opts.Port)
	if code := i.setupCode(ctx, started); code != "" {
		i.say("")
		i.say("Code d'installation, à saisir une seule fois : %s", code)
	}
	return nil
}

// ownImage retrouve l'image d'où la commande a été lancée : pour mettre à
// jour, il suffit de lancer une version plus récente.
func (i *installer) ownImage(ctx context.Context) (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", err
	}
	self, err := i.docker.ContainerInspect(ctx, host, client.ContainerInspectOptions{})
	if err != nil || self.Container.Config == nil {
		return "", errors.New("image inconnue, précisez-la avec --image")
	}
	return self.Container.Config.Image, nil
}

// pin fige l'image par son empreinte, pour que tous les serveurs lancent
// exactement la même. Une image construite sur place n'en a pas.
func (i *installer) pin(ctx context.Context, image string) (string, error) {
	if strings.Contains(image, "@") {
		return image, nil
	}
	img, err := i.docker.ImageInspect(ctx, image)
	if err != nil {
		return "", fmt.Errorf("image %s introuvable sur ce serveur : %w", image, err)
	}
	repo := image
	if n := strings.LastIndex(image, ":"); n > strings.LastIndex(image, "/") {
		repo = image[:n]
	}
	for _, d := range img.RepoDigests {
		// Seule une adresse de registre contient un point ou un « / ».
		if strings.HasPrefix(d, repo+"@") && strings.Contains(repo, "/") {
			return image + "@" + strings.TrimPrefix(d, repo+"@"), nil
		}
	}
	return image, nil
}

func labels() map[string]string { return map[string]string{labelStack: stack} }

func owned() client.Filters { return client.Filters{}.Add("label", labelStack+"="+stack) }

func (i *installer) network(ctx context.Context) (string, error) {
	list, err := i.docker.NetworkList(ctx, client.NetworkListOptions{Filters: owned()})
	if err != nil {
		return "", err
	}
	for _, n := range list.Items {
		if n.Name == network {
			return n.ID, nil
		}
	}
	res, err := i.docker.NetworkCreate(ctx, network, client.NetworkCreateOptions{Driver: "overlay", Internal: true, Labels: labels()})
	if err != nil {
		return "", fmt.Errorf("créer le réseau : %w", err)
	}
	i.say("Réseau créé")
	return res.ID, nil
}

func (i *installer) secrets(ctx context.Context) (map[string]string, error) {
	list, err := i.docker.SecretList(ctx, client.SecretListOptions{Filters: owned()})
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, s := range list.Items {
		ids[s.Spec.Name] = s.ID
	}
	create := func(name string, data []byte) error {
		res, err := i.docker.SecretCreate(ctx, client.SecretCreateOptions{Spec: swarm.SecretSpec{
			Annotations: swarm.Annotations{Name: name, Labels: labels()}, Data: data,
		}})
		if err != nil {
			return fmt.Errorf("créer le secret %s : %w", name, err)
		}
		ids[name] = res.ID
		return nil
	}
	if ids[secretKey] == "" {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		if err := create(secretKey, []byte(hex.EncodeToString(key))); err != nil {
			return nil, err
		}
		i.say("Clé de chiffrement créée")
	}
	switch {
	case ids[secretAgent] == "" && ids[secretSrv] == "":
		b, err := pki.Generate(time.Now())
		if err != nil {
			return nil, err
		}
		if err := errors.Join(create(secretAgent, b.Agent), create(secretSrv, b.Server)); err != nil {
			return nil, err
		}
		i.say("Certificats créés")
	case ids[secretAgent] == "" || ids[secretSrv] == "":
		return nil, errors.New("un des deux certificats manque. Désinstallez Nexora, puis réinstallez-le : vos données sont conservées")
	}
	return ids, nil
}

func (i *installer) services(ctx context.Context) (map[string]swarm.Service, error) {
	list, err := i.docker.ServiceList(ctx, client.ServiceListOptions{Filters: owned(), Status: true})
	if err != nil {
		return nil, err
	}
	out := map[string]swarm.Service{}
	for _, s := range list.Items {
		out[s.Spec.Name] = s
	}
	return out, nil
}

func (i *installer) apply(ctx context.Context, spec swarm.ServiceSpec, old swarm.Service) error {
	if old.ID == "" {
		if _, err := i.docker.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec}); err != nil {
			return fmt.Errorf("créer %s : %w", spec.Name, err)
		}
		i.say("Service %s créé", spec.Name)
		return nil
	}
	spec.TaskTemplate.ForceUpdate = old.Spec.TaskTemplate.ForceUpdate
	if _, err := i.docker.ServiceUpdate(ctx, old.ID, client.ServiceUpdateOptions{Version: old.Version, Spec: spec}); err != nil {
		return fmt.Errorf("mettre à jour %s : %w", spec.Name, err)
	}
	i.say("Service %s mis à jour", spec.Name)
	return nil
}

func (i *installer) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, waitLimit)
	defer cancel()
	i.say("Démarrage en cours")
	steady := 0
	for {
		list, err := i.services(ctx)
		if err != nil && ctx.Err() == nil {
			return err
		}
		late := []string{}
		for name, s := range list {
			if strings.HasPrefix(name, localPrefix) {
				continue // attend sa cible, qui peut être arrêtée
			}
			busy := s.UpdateStatus != nil && s.UpdateStatus.State == swarm.UpdateStateUpdating
			if s.ServiceStatus == nil || busy || s.ServiceStatus.DesiredTasks == 0 || s.ServiceStatus.RunningTasks < s.ServiceStatus.DesiredTasks {
				late = append(late, name)
			}
		}
		// Un service qui plante au démarrage compte brièvement comme lancé.
		if steady++; len(late) > 0 {
			steady = 0
		}
		if steady >= 3 {
			return nil
		}
		select {
		case <-ctx.Done():
			slices.Sort(late)
			return fmt.Errorf("ces services ne démarrent pas : %s. Regardez « docker service ps --no-trunc %s »", strings.Join(late, ", "), strings.Join(late, " "))
		case <-time.After(time.Second):
		}
	}
}

var codeLine = regexp.MustCompile(regexp.QuoteMeta(SetupMarker) + `([A-Z0-9-]{14})`)

// setupCode lit le code que le serveur écrit tant qu'aucun compte n'existe.
func (i *installer) setupCode(ctx context.Context, since time.Time) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := i.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", "com.docker.swarm.service.name=nexora_serveur")})
	if err != nil || len(list.Items) == 0 {
		return ""
	}
	logs, err := i.docker.ContainerLogs(ctx, list.Items[0].ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return ""
	}
	defer logs.Close()
	code := ""
	for scan := bufio.NewScanner(logs); scan.Scan(); {
		if m := codeLine.FindStringSubmatch(scan.Text()); m != nil {
			code = m[1]
		}
	}
	return code
}

func portOf(args []string) int {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--listen="); ok {
			if ap, err := netip.ParseAddrPort(v); err == nil {
				return int(ap.Port())
			}
		}
	}
	return 0
}

func specs(o Options, node, netID string, secrets map[string]string) []swarm.ServiceSpec {
	secret := func(name, file string) *swarm.SecretReference {
		return &swarm.SecretReference{SecretID: secrets[name], SecretName: name, File: &swarm.SecretReferenceFileTarget{
			Name: file, UID: "10001", GID: "10001", Mode: 0o400,
		}}
	}
	volume := func(name, target string) mount.Mount {
		return mount.Mount{Type: mount.TypeVolume, Source: name, Target: target, VolumeOptions: &mount.VolumeOptions{Labels: labels()}}
	}
	mib := func(n int64) *swarm.ResourceRequirements {
		return &swarm.ResourceRequirements{Limits: &swarm.Limit{MemoryBytes: n << 20, Pids: 200}}
	}
	build := func(name string, c swarm.ContainerSpec, res *swarm.ResourceRequirements, constraint, net string) swarm.ServiceSpec {
		stop, delay := 10*time.Second, 3*time.Second
		c.Image, c.Labels = o.Image, labels()
		c.ReadOnly, c.StopGracePeriod = true, &stop
		c.CapabilityDrop = []string{"ALL"}
		c.Privileges = &swarm.Privileges{NoNewPrivileges: true}
		l := labels()
		l[labelImage] = o.Image
		return swarm.ServiceSpec{
			Annotations: swarm.Annotations{Name: name, Labels: l},
			TaskTemplate: swarm.TaskSpec{
				ContainerSpec: &c, Resources: res,
				Placement:     &swarm.Placement{Constraints: []string{constraint}},
				RestartPolicy: &swarm.RestartPolicy{Condition: swarm.RestartPolicyConditionAny, Delay: &delay},
				Networks:      []swarm.NetworkAttachmentConfig{{Target: net}},
				LogDriver:     &swarm.Driver{Name: "json-file", Options: map[string]string{"max-size": "10m", "max-file": "3"}},
			},
			// L'ancienne version s'arrête avant la nouvelle : elles partagent la base.
			UpdateConfig: &swarm.UpdateConfig{Parallelism: 1, Order: swarm.UpdateOrderStopFirst, FailureAction: swarm.UpdateFailureActionRollback, Monitor: 10 * time.Second},
		}
	}
	health := &container.HealthConfig{Test: []string{"CMD", "/nexora", "health"}, Interval: 15 * time.Second, Timeout: 4 * time.Second, Retries: 4, StartPeriod: 20 * time.Second}
	one := uint64(1)

	agent := build("nexora_agent", swarm.ContainerSpec{
		Args: []string{"agent"}, User: "0:0",
		Env:    []string{"NEXORA_TLS=/run/secrets/tls", "NEXORA_LISTEN=:" + strconv.Itoa(AgentPort)},
		Mounts: []mount.Mount{{Type: mount.TypeBind, Source: "/var/run/docker.sock", Target: "/var/run/docker.sock", ReadOnly: true}, volume(volOut, gate.OutDir)},
		Secrets: []*swarm.SecretReference{{SecretID: secrets[secretAgent], SecretName: secretAgent,
			File: &swarm.SecretReferenceFileTarget{Name: "tls", UID: "0", GID: "0", Mode: 0o400}}},
	}, mib(256), "node.platform.os==linux", netID)
	agent.Mode = swarm.ServiceMode{Global: &swarm.GlobalService{}}

	server := build("nexora_serveur", swarm.ContainerSpec{
		Args: []string{"server"}, User: runAs,
		Env: []string{
			"NEXORA_TLS=/run/secrets/tls", "NEXORA_KEY=/run/secrets/key", "NEXORA_DATA=" + DataDir,
			"NEXORA_SOCKET=" + Socket, "NEXORA_AGENTS=tasks.nexora_agent:" + strconv.Itoa(AgentPort), "NEXORA_HOSTS=" + o.Hosts,
		},
		Mounts:      []mount.Mount{volume(volData, DataDir), volume(volSocket, "/run/nexora")},
		Secrets:     []*swarm.SecretReference{secret(secretSrv, "tls"), secret(secretKey, "key")},
		Healthcheck: health,
	}, mib(384), "node.id=="+node, netID)
	server.Mode = swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &one}}

	gate := build("nexora_acces", swarm.ContainerSpec{
		Args:   []string{"gate", "--listen=127.0.0.1:" + strconv.Itoa(o.Port), "--socket=" + Socket, "--local=" + gate.LocalDir, "--out=" + gate.OutDir},
		User:   runAs,
		Mounts: []mount.Mount{volume(volSocket, "/run/nexora"), volume(volLocal, gate.LocalDir), volume(volOut, gate.OutDir)},
	}, mib(64), "node.id=="+node, "host")
	gate.Mode = swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &one}}

	return []swarm.ServiceSpec{agent, server, gate}
}

// Remove retire les services, le réseau et les secrets de Nexora. Le volume
// des données reste, sauf demande contraire.
func Remove(ctx context.Context, out io.Writer) error {
	i, _, err := connect(ctx, out)
	if err != nil {
		return err
	}
	list, err := i.services(ctx)
	if err != nil {
		return err
	}
	for name, s := range list {
		if _, err := i.docker.ServiceRemove(ctx, s.ID, client.ServiceRemoveOptions{}); err != nil {
			return err
		}
		i.say("Service %s retiré", name)
	}
	if err := hostprog.Stop(ctx, i.docker); err != nil {
		return fmt.Errorf("retirer le pare-feu : %w", err)
	}
	// Les relais des services Compose sont des conteneurs ordinaires.
	left, err := i.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: owned()})
	if err != nil {
		return err
	}
	for _, c := range left.Items {
		if c.Labels["com.docker.swarm.service.id"] == "" {
			if _, err := i.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
				return err
			}
		}
	}
	secrets, err := i.docker.SecretList(ctx, client.SecretListOptions{Filters: owned()})
	if err != nil {
		return err
	}
	for _, s := range secrets.Items {
		// La clé reste avec les données : sans elle, la base est illisible.
		if s.Spec.Name == secretKey {
			continue
		}
		if _, err := i.docker.SecretRemove(ctx, s.ID, client.SecretRemoveOptions{}); err != nil {
			return err
		}
	}
	// Le réseau n'est libre qu'une fois les conteneurs arrêtés, et Docker met
	// quelques secondes à l'oublier : une réinstallation immédiate en dépend.
	for range 60 {
		left, err := i.docker.NetworkList(ctx, client.NetworkListOptions{Filters: owned()})
		if err != nil {
			return err
		}
		if len(left.Items) == 0 {
			break
		}
		for _, n := range left.Items {
			_, _ = i.docker.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{})
		}
		time.Sleep(time.Second)
	}
	i.say("Nexora est retiré. Vos services n'ont pas été modifiés.")
	i.say("Le compte et l'historique restent dans le volume %s et la clé %s.", volData, secretKey)
	return nil
}
