package k3s

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	// Root est la racine du serveur, vue du conteneur.
	Root = "/host"
	// copies garde l'état du cluster d'avant une mise à jour.
	copies  = "/var/lib/nexora/save/kubernetes"
	keep    = 3
	dataDir = "/var/lib/rancher/k3s/server"
	account = "nexora"
)

// Order accompagne une action.
type Order struct {
	Used  []string       `json:"used"` // plages d'adresses déjà prises par Docker
	Ports core.KubePorts `json:"ports"`
	// Watch liste les ports ouverts par Docker : ils doivent répondre après
	// l'installation comme avant.
	Watch []int `json:"watch"`
}

type Answer struct {
	Refused string          `json:"refused,omitempty"`
	Site    core.KubeSite   `json:"site"`
	Access  core.KubeAccess `json:"access"`
}

// host agit sur le serveur. run change pour les tests.
type host struct {
	root string
	run  func(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error)
}

// enter lance une commande du serveur comme si elle y avait été tapée.
func enter(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "/usr/bin/nsenter", append([]string{"-t", "1", "-m", "-u", "-i", "-n", "--"}, args...)...)
	c.Dir, c.Stdin = "/", stdin
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C"}
	c.SysProcAttr = &syscall.SysProcAttr{Chroot: Root}
	var problems bytes.Buffer
	c.Stderr = &problems
	out, err := c.Output()
	if err != nil {
		err = fmt.Errorf("%s : %w (%s)", args[0], err, last(problems.String()))
	}
	return out, err
}

func last(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-3):], " ; ")
}

// Serve exécute une action et écrit sa réponse.
func Serve(ctx context.Context, action string, in io.Reader, out io.Writer) error {
	var o Order
	if err := json.NewDecoder(in).Decode(&o); err != nil {
		return err
	}
	used := []netip.Prefix{}
	for _, u := range o.Used {
		if p, err := netip.ParsePrefix(u); err == nil {
			used = append(used, p)
		}
	}
	a, err := (&host{root: Root, run: enter}).do(ctx, core.KubeAction(action), used, o)
	var refusal core.Refusal
	if errors.As(err, &refusal) {
		a.Refused, err = refusal.Error(), nil
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

func (h *host) do(ctx context.Context, action core.KubeAction, used []netip.Prefix, o Order) (a Answer, err error) {
	if a.Site, err = h.site(ctx, used); err != nil || action == "site" {
		return a, err
	}
	there := a.Site.Installed != ""
	switch {
	case action == core.KubeInstall && there:
		return a, core.Refusal("K3s est déjà installé sur ce serveur.")
	case action != core.KubeInstall && !there:
		return a, core.Refusal("K3s n'est pas installé sur ce serveur.")
	case (action == core.KubeUpgrade || action == core.KubeRemove || action == core.KubeOpen) && !a.Site.Ours:
		return a, core.Refusal("Ce K3s n'a pas été installé par Nexora, qui n'y touche pas.")
	case len(a.Site.Blocks) > 0:
		return a, core.Refusal(a.Site.Blocks[0])
	}
	switch action {
	case core.KubeInstall:
		before := answering(ctx, o.Watch)
		err := h.install(ctx, a.Site)
		if err == nil {
			err = still(ctx, before)
		}
		if err != nil {
			undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			if uerr := h.remove(undo); uerr != nil {
				slog.Error("défaire l'installation", "erreur", uerr)
			}
			return a, fmt.Errorf("installer K3s, tout a été retiré : %w", err)
		}
		a.Access, err = h.access(ctx)
	case core.KubeAdopt:
		a.Access, err = h.access(ctx)
	case core.KubeUpgrade:
		err = h.upgrade(ctx, a.Site.Installed)
	case core.KubeRemove:
		err = h.remove(ctx)
	case core.KubeOpen:
		err = h.open(ctx, o.Ports, a.Site.Public)
	default:
		err = core.Refusal("Action inconnue.")
	}
	a.Access.Ours = a.Site.Ours || action == core.KubeInstall
	return a, err
}

// config est relue par K3s à chaque démarrage. host-gw évite d'ouvrir un port
// UDP au réseau pour un cluster d'un seul serveur.
func config(s core.KubeSite) string {
	return mark + ` Il sera effacé si vous retirez Kubernetes depuis Nexora.
write-kubeconfig-mode: "0600"
secrets-encryption: true
flannel-backend: host-gw
cluster-cidr: ` + s.Pods + `
service-cidr: ` + s.Virtual + `
disable:
  - traefik
  - servicelb
`
}

func (h *host) install(ctx context.Context, s core.KubeSite) error {
	if err := os.MkdirAll(h.path(filepath.Dir(configFile)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(h.path(configFile), []byte(config(s)), 0o600); err != nil {
		return err
	}
	if h.ufw() {
		for _, r := range []string{s.Pods, s.Virtual} {
			if _, err := h.run(ctx, nil, "ufw", "allow", "from", r, "to", "any", "comment", "Kubernetes, par Nexora"); err != nil {
				return err
			}
		}
	}
	if err := h.place(ctx); err != nil {
		return err
	}
	// Le script officiel écrit le service systemd et de quoi tout désinstaller.
	_, err := h.run(ctx, nil, "env", "INSTALL_K3S_SKIP_DOWNLOAD=true", "INSTALL_K3S_SKIP_SELINUX_RPM=true", "sh", filepath.Join(Bay, script))
	if err != nil {
		return errors.Join(err, h.journal(ctx))
	}
	return h.ready(ctx)
}

// place copie le programme vérifié à sa place, d'un seul coup.
func (h *host) place(ctx context.Context) error {
	if _, err := h.run(ctx, nil, "install", "-m", "0755", "-o", "root", "-g", "root", filepath.Join(Bay, program), binary+".neuf"); err != nil {
		return err
	}
	_, err := h.run(ctx, nil, "mv", "-f", binary+".neuf", binary)
	return err
}

func (h *host) journal(ctx context.Context) error {
	out, _ := h.run(ctx, nil, "journalctl", "-u", "k3s", "-n", "5", "--no-pager", "-o", "cat")
	return errors.New(last(string(out)))
}

// ready attend que l'API réponde et que le serveur accepte des pods.
func (h *host) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		out, err := h.kubectl(ctx, nil, "get", "nodes", "-o", `jsonpath={.items[*].status.conditions[?(@.type=="Ready")].status}`)
		if err == nil && strings.Contains(string(out), "True") {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("K3s ne démarre pas"), h.journal(context.WithoutCancel(ctx)))
		case <-time.After(2 * time.Second):
		}
	}
}

func (h *host) kubectl(ctx context.Context, in io.Reader, args ...string) ([]byte, error) {
	return h.run(ctx, in, append([]string{binary, "kubectl", "--kubeconfig", accessFile}, args...)...)
}

// identity est le compte de Nexora dans le cluster. Il se retire avec
// « kubectl delete clusterrolebinding nexora ».
const identity = `apiVersion: v1
kind: ServiceAccount
metadata: {name: ` + account + `, namespace: kube-system}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: ` + account + `}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{kind: ServiceAccount, name: ` + account + `, namespace: kube-system}]
---
apiVersion: v1
kind: Secret
metadata:
  name: ` + account + `
  namespace: kube-system
  annotations: {kubernetes.io/service-account.name: ` + account + `}
type: kubernetes.io/service-account-token
`

func (h *host) access(ctx context.Context) (core.KubeAccess, error) {
	var none core.KubeAccess
	text, err := os.ReadFile(h.path(accessFile))
	if err != nil {
		return none, core.Refusal("Ce serveur fait partie d'un cluster K3s sans le diriger. Reliez plutôt son serveur principal.")
	}
	address, ca, err := parseAccess(text)
	if err != nil {
		return none, err
	}
	if _, err := h.kubectl(ctx, strings.NewReader(identity), "apply", "-f", "-"); err != nil {
		return none, err
	}
	for range 30 {
		out, err := h.kubectl(ctx, nil, "-n", "kube-system", "get", "secret", account, "-o", "jsonpath={.data.token}")
		if err != nil {
			return none, err
		}
		if token, err := base64.StdEncoding.DecodeString(string(out)); err == nil && len(token) > 0 {
			return core.KubeAccess{Address: address, CA: ca, Token: string(token)}, nil
		}
		time.Sleep(time.Second)
	}
	return none, errors.New("K3s n'a pas donné d'accès à Nexora")
}

func parseAccess(text []byte) (address string, ca []byte, err error) {
	var f struct {
		Clusters []struct {
			Cluster struct {
				Server string `yaml:"server"`
				CA     string `yaml:"certificate-authority-data"`
			} `yaml:"cluster"`
		} `yaml:"clusters"`
	}
	if err := yaml.Unmarshal(text, &f); err != nil || len(f.Clusters) == 0 {
		return "", nil, errors.New("accès de K3s illisible")
	}
	u, err := url.Parse(f.Clusters[0].Cluster.Server)
	if err != nil {
		return "", nil, err
	}
	ca, err = base64.StdEncoding.DecodeString(f.Clusters[0].Cluster.CA)
	return u.Host, ca, err
}

var minor = regexp.MustCompile(`^v1\.(\d+)\.`)

// step refuse de sauter une version mineure : Kubernetes ne le permet pas.
func step(from, to string) error {
	a, b := minor.FindStringSubmatch(from), minor.FindStringSubmatch(to)
	if a == nil || b == nil {
		return core.Refusal("La version de ce K3s (" + from + ") est inconnue de Nexora.")
	}
	x, _ := strconv.Atoi(a[1])
	y, _ := strconv.Atoi(b[1])
	switch {
	case from == to:
		return core.Refusal("K3s est déjà à cette version.")
	case y < x:
		return core.Refusal("Ce K3s est plus récent que celui que Nexora installe.")
	case y > x+1:
		return core.Refusal("Kubernetes se met à jour une version à la fois, et celui-ci en a sauté plusieurs. Mettez K3s à jour à la main jusqu'à la version précédant " + to + ".")
	}
	return nil
}

// upgrade remplace le programme. Les pods continuent pendant que K3s redémarre.
// Si la nouvelle version ne démarre pas, l'ancienne et ses données reviennent.
func (h *host) upgrade(ctx context.Context, from string) error {
	if err := step(from, Version); err != nil {
		return err
	}
	copied := filepath.Join(copies, "k3s-"+time.Now().UTC().Format("2006-01-02-150405"))
	if _, err := h.run(ctx, nil, "mkdir", "-p", "-m", "0700", copied); err != nil {
		return err
	}
	if _, err := h.run(ctx, nil, "systemctl", "stop", "k3s"); err != nil {
		return err
	}
	err := func() error {
		if _, err := h.run(ctx, nil, "cp", "-a", dataDir, binary, copied); err != nil {
			return err
		}
		if err := h.place(ctx); err != nil {
			return err
		}
		if _, err := h.run(ctx, nil, "systemctl", "start", "k3s"); err != nil {
			return errors.Join(err, h.journal(ctx))
		}
		return h.ready(ctx)
	}()
	if err != nil {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
		defer cancel()
		return errors.Join(fmt.Errorf("la mise à jour a échoué, l'ancienne version est revenue : %w", err), h.revert(back, copied))
	}
	h.prune()
	return nil
}

func (h *host) revert(ctx context.Context, copied string) error {
	if _, err := h.run(ctx, nil, "systemctl", "stop", "k3s"); err != nil {
		slog.Warn("arrêter K3s", "erreur", err)
	}
	if h.has(filepath.Join(copied, "k3s")) { // la copie est allée au bout : elle vient en dernier
		data := filepath.Join(copied, filepath.Base(dataDir))
		if _, err := h.run(ctx, nil, "sh", "-c", `rm -rf "$2" && cp -a "$1" "$2" && install -m 0755 "$3" "$4.neuf" && mv -f "$4.neuf" "$4"`, "sh", data, dataDir, filepath.Join(copied, "k3s"), binary); err != nil {
			return err
		}
	}
	if _, err := h.run(ctx, nil, "systemctl", "start", "k3s"); err != nil {
		return err
	}
	return h.ready(ctx)
}

func (h *host) prune() {
	list, _ := filepath.Glob(filepath.Join(h.path(copies), "k3s-*"))
	slices.Sort(list)
	for _, d := range list[:max(0, len(list)-keep)] {
		if err := os.RemoveAll(d); err != nil {
			slog.Warn("retirer une vieille copie", "erreur", err)
		}
	}
}

// remove retire K3s, ses pods et leurs volumes.
func (h *host) remove(ctx context.Context) error {
	var c struct {
		Pods    string `yaml:"cluster-cidr"`
		Virtual string `yaml:"service-cidr"`
	}
	text, _ := os.ReadFile(h.path(configFile))
	if yaml.Unmarshal(text, &c) == nil && h.ufw() {
		for _, r := range []string{c.Pods, c.Virtual} {
			if r == "" {
				continue
			}
			if _, err := h.run(ctx, nil, "ufw", "delete", "allow", "from", r, "to", "any"); err != nil {
				slog.Warn("retirer une règle d'ufw", "erreur", err)
			}
		}
	}
	const undo = "/usr/local/bin/k3s-uninstall.sh"
	if h.has(undo) {
		if _, err := h.run(ctx, nil, undo); err != nil && h.has(binary) {
			return err
		}
	}
	return errors.Join(os.RemoveAll(h.path("/etc/rancher/k3s")), os.RemoveAll(h.path(binary)), os.RemoveAll(h.path(Bay)))
}
