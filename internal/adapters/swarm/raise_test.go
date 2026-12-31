package swarm

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/LeoMa33/nexora/internal/core"
)

func box(change func(*container.InspectResponse)) container.InspectResponse {
	id := strings.Repeat("ab", 32)
	c := container.InspectResponse{
		ID: id, Name: "/club-web-1", Created: "2026-12-31T10:00:00Z", State: &container.State{Running: true},
		Config: &container.Config{
			Image: "nginx:1.28", Hostname: id[:12], Entrypoint: []string{"/start"}, Cmd: []string{"serve"}, Env: []string{"PATH=/bin", "MODE=vrai"}, User: "101",
			Labels: map[string]string{labelProject: "club", labelComposed: "web", labelNumber: "1", "com.docker.compose.config-hash": "x", "maintainer": "eux", "à": "moi", labelDepends: "db:service_healthy:false,cache:service_started:true"},
		},
		HostConfig: &container.HostConfig{ShmSize: usualShm, RestartPolicy: container.RestartPolicy{Name: "always"}, NetworkMode: "club_default"},
		NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{
			"club_default": {NetworkID: "n1", Aliases: []string{"web", id[:12], "site"}},
		}},
	}
	if change != nil {
		change(&c)
	}
	return c
}

var plainImage = image.InspectResponse{ID: "sha256:1", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("1", 64)}, Config: &dockerspec.DockerOCIImageConfig{
	ImageConfig: ocispec.ImageConfig{Entrypoint: []string{"/start"}, Cmd: []string{"serve"}, Env: []string{"PATH=/bin"}, User: "101", Labels: map[string]string{"maintainer": "eux"}},
}}

func TestComposedSpecKeepsOnlyWhatTheProjectSaid(t *testing.T) {
	c := composedSpec("cid", []container.InspectResponse{box(nil)}, plainImage)
	s := c.spec.TaskTemplate.ContainerSpec
	if s.Command != nil || s.Args != nil || s.User != "" || s.Hostname != "" || !slices.Equal(s.Env, []string{"MODE=vrai"}) {
		t.Fatalf("ce que fixe l'image est recopié : %+v", s)
	}
	if s.Labels["maintainer"] != "" || s.Labels["à"] != "moi" || s.Labels["com.docker.compose.config-hash"] != "" || s.Labels[labelProject] != "" {
		t.Fatal(s.Labels)
	}
	if len(s.Mounts) != 0 || len(c.refused) != 0 || len(c.notes) != 0 || c.running != 1 || c.restart != "always" {
		t.Fatalf("%+v", c)
	}
	if !slices.Equal(c.nets[0].names, []string{"club-web-1", "site", "web"}) || !slices.Equal(c.needs, []string{"db", "cache"}) {
		t.Fatal(c.nets, c.needs)
	}

	c = composedSpec("cid", []container.InspectResponse{box(func(x *container.InspectResponse) {
		x.Config.Cmd, x.Config.Hostname = []string{"serve", "--fort"}, "pilote"
	})}, plainImage)
	if s := c.spec.TaskTemplate.ContainerSpec; s.Command != nil || len(s.Args) != 2 || s.Hostname != "pilote" {
		t.Fatalf("%+v", s)
	}
}

func TestComposedSpecPortsAndData(t *testing.T) {
	on := func(ip, port string) network.PortBinding {
		b := network.PortBinding{HostPort: port}
		if ip != "" {
			b.HostIP = netip.MustParseAddr(ip)
		}
		return b
	}
	ranged := box(func(x *container.InspectResponse) {
		p := network.MustParsePort("80/tcp")
		x.HostConfig.PortBindings = network.PortMap{p: {on("", "8000-8001")}}
		x.NetworkSettings.Ports = network.PortMap{p: {on("0.0.0.0", "8001")}}
	})
	if c := composedSpec("cid", []container.InspectResponse{ranged}, plainImage); len(c.ports) != 1 || c.ports[0].Published != 8001 {
		t.Fatal(c.ports, c.notes)
	}
	hidden := strings.Repeat("0f", 32)
	make := func(n string) container.InspectResponse {
		return box(func(x *container.InspectResponse) {
			x.Config.Labels[labelNumber] = n
			x.HostConfig.PortBindings = network.PortMap{
				network.MustParsePort("80/tcp"):   {on("0.0.0.0", "8080"), on("::", "8080")},
				network.MustParsePort("5432/tcp"): {on("127.0.0.1", "5432")},
				network.MustParsePort("9000/tcp"): {on("10.0.0.4", "9000")},
			}
			x.HostConfig.ShmSize, x.HostConfig.Tmpfs = 256<<20, map[string]string{"/run/x": "size=8m,mode=700"}
			x.Mounts = []container.MountPoint{
				{Type: mount.TypeVolume, Name: "club_data", Destination: "/data", RW: true},
				{Type: mount.TypeVolume, Name: hidden, Destination: "/cache", RW: true},
				{Type: mount.TypeBind, Source: "/srv/club/a.conf", Destination: "/etc/a.conf", Propagation: "rprivate"},
			}
		})
	}
	c := composedSpec("cid", []container.InspectResponse{make("1")}, plainImage)
	if len(c.ports) != 1 || c.ports[0] != (core.DraftPort{Target: 80, Published: 8080, Protocol: "tcp", Mode: "host"}) {
		t.Fatal(c.ports)
	}
	if len(c.locals) != 1 || c.locals[0] != (core.MoveLocal{Port: 5432, Target: 5432}) {
		t.Fatal(c.locals)
	}
	if !slices.ContainsFunc(c.notes, func(n string) bool { return strings.Contains(n, "9000") && strings.Contains(n, "reste fermé") }) {
		t.Fatal("un port ouvert sur une seule adresse doit le rester, ou être signalé :", c.notes)
	}
	got := map[string]mount.Mount{}
	for _, m := range c.spec.TaskTemplate.ContainerSpec.Mounts {
		got[m.Target] = m
	}
	if got["/data"].Source != "club_data" || got["/cache"].Source != hidden || !got["/etc/a.conf"].ReadOnly || got["/etc/a.conf"].BindOptions != nil ||
		got["/run/x"].TmpfsOptions.SizeBytes != 8<<20 || got["/dev/shm"].TmpfsOptions.SizeBytes != 256<<20 {
		t.Fatalf("%+v", got)
	}

	// À deux, un volume sans nom ne peut pas être partagé, ni un port tenu en direct.
	c = composedSpec("cid", []container.InspectResponse{make("1"), make("2")}, plainImage)
	if c.ports[0].Mode != "ingress" || slices.ContainsFunc(c.spec.TaskTemplate.ContainerSpec.Mounts, func(m mount.Mount) bool { return m.Source == hidden }) {
		t.Fatalf("%+v", c)
	}
}

func TestComposedSpecRefusesWhatSwarmCannotDo(t *testing.T) {
	for name, change := range map[string]func(*container.HostConfig){
		"privilégié": func(h *container.HostConfig) { h.Privileged = true },
		"appareil":   func(h *container.HostConfig) { h.Devices = []container.DeviceMapping{{PathOnHost: "/dev/x"}} },
		"pid":        func(h *container.HostConfig) { h.PidMode = "host" },
		"partage":    func(h *container.HostConfig) { h.NetworkMode = "container:abc" },
		"sécurité":   func(h *container.HostConfig) { h.SecurityOpt = []string{"seccomp={}"} },
	} {
		c := composedSpec("cid", []container.InspectResponse{box(func(x *container.InspectResponse) { change(x.HostConfig) })}, plainImage)
		if len(c.refused) != 1 {
			t.Errorf("%s : %v", name, c.refused)
		}
	}
	c := composedSpec("cid", []container.InspectResponse{box(func(x *container.InspectResponse) {
		x.HostConfig.SecurityOpt = []string{"no-new-privileges:true", "apparmor=unconfined"}
	})}, plainImage)
	if p := c.spec.TaskTemplate.ContainerSpec.Privileges; len(c.refused) > 0 || p == nil || !p.NoNewPrivileges || p.AppArmor == nil {
		t.Fatalf("%+v", c.refused)
	}
}

func TestPrintIgnoresAStop(t *testing.T) {
	print := func(change func(*container.InspectResponse)) string {
		return composedSpec("cid", []container.InspectResponse{box(change)}, plainImage).print()
	}
	first := print(nil)
	if print(func(x *container.InspectResponse) {
		x.State.Running, x.HostConfig.RestartPolicy.Name = false, "no"
		x.NetworkSettings.Networks["club_default"].NetworkID = ""
	}) != first {
		t.Fatal("un simple arrêt passe pour une modification")
	}
	if print(func(x *container.InspectResponse) { x.Config.Env = append(x.Config.Env, "B=1") }) == first {
		t.Fatal("une variable de plus passe inaperçue")
	}
}

func TestPinned(t *testing.T) {
	sum := "sha256:" + strings.Repeat("1", 64)
	img := image.InspectResponse{RepoDigests: []string{"autre@sha256:" + strings.Repeat("2", 64), "ghcr.io/moi/app@" + sum}}
	if ref, digest, ok := pinned("ghcr.io/moi/app", img); !ok || ref != "ghcr.io/moi/app:latest" || digest != sum {
		t.Fatal(ref, digest, ok)
	}
	// Construite ici : le stockage récent lui donne une empreinte quand même.
	img.Identity = &image.Identity{Build: []image.BuildIdentity{{Ref: "x"}}}
	if _, _, ok := pinned("ghcr.io/moi/app", img); ok {
		t.Fatal("une image construite ici passe pour publiée")
	}
}

func TestRestartRoundTrip(t *testing.T) {
	for _, s := range []string{"no", "always", "unless-stopped", "on-failure", "on-failure:3"} {
		if got := restartText(restartPolicy(s)); got != s {
			t.Errorf("%s devient %s", s, got)
		}
	}
}

func TestInOrder(t *testing.T) {
	unit := func(name string, needs ...string) composeUnit {
		return composeUnit{id: name, project: "p", name: name, needs: needs}
	}
	got := []string{}
	for _, c := range inOrder([]composeUnit{unit("web", "api"), unit("api", "db", "absent"), unit("db"), unit("x", "y"), unit("y", "x")}) {
		got = append(got, c.name)
	}
	if strings.Join(got, " ") != "db api web x y" {
		t.Fatal(got)
	}
}

func TestTwinNeverReusesAName(t *testing.T) {
	net := network.Summary{Network: network.Network{Name: "club_default", Labels: map[string]string{"com.docker.compose.network": "default"}}}
	other := network.Summary{Network: network.Network{Name: "club_default_swarm"}}
	if got := twin("club", net, []network.Summary{net}); got != "club_default_swarm" {
		t.Fatal(got)
	}
	if got := twin("club", net, []network.Summary{net, other}); got != "club_default_swarm2" {
		t.Fatal(got)
	}
	if got := twin("club2", net, []network.Summary{net}); got != "club2_default" {
		t.Fatal(got)
	}
}

func TestGuestsLeavesOutMovedAndOwn(t *testing.T) {
	net := network.Summary{Network: network.Network{ID: "n1", Name: "club_default"}}
	at := func(name string, labels map[string]string) container.Summary {
		return container.Summary{Names: []string{"/" + name}, Labels: labels, NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{"club_default": {NetworkID: "n1"}}}}
	}
	web := map[string]string{labelProject: "club", labelComposed: "web"}
	list := []container.Summary{at("web", web), at("db", map[string]string{labelProject: "club", labelComposed: "db"}), at("npm", nil), at("relais", map[string]string{labelStack: ownStack})}
	got := guests(net, list, "node", []string{composeID("node", web)})
	if len(got) != 2 || got[0].Names[0] != "/db" || got[1].Names[0] != "/npm" {
		t.Fatalf("%+v", got)
	}
}

func TestStumbles(t *testing.T) {
	at := func(state swarm.TaskState, why string, s int) swarm.Task {
		return swarm.Task{Status: swarm.TaskStatus{State: state, Err: why, Timestamp: time.Unix(int64(s), 0)}}
	}
	n, why := stumbles([]swarm.Task{at(swarm.TaskStateFailed, "task: non-zero exit (1)", 1), at(swarm.TaskStateRejected, "No such image.", 2), at(swarm.TaskStateRunning, "", 3)})
	if n != 2 || why != "No such image" {
		t.Fatal(n, why)
	}
}

func TestLooseIn(t *testing.T) {
	got := looseIn([]string{"/data/dump.rdb", "/data/aof", "/data/aof/1", "/var/cache/nginx/x", "/tmp/a", "/srv/files", "/srv/files/a", "/root/.bash_history", "/app/__pycache__/x"}, []string{"/srv/files"})
	if !slices.Equal(got, []string{"/data"}) {
		t.Fatal(got)
	}
}

func TestASwarmTaskIsNeverACompose(t *testing.T) {
	l := map[string]string{labelProject: "club", labelComposed: "web"}
	if composeID("n", l) == "" {
		t.Fatal("un conteneur Compose n'est plus reconnu")
	}
	if l[labelService] = "abc"; composeID("n", l) != "" {
		t.Fatal("un conteneur de Swarm passe pour Compose")
	}
}
