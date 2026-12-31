// Package hostprog pose sur un serveur le programme hôte de Nexora : un
// conteneur hors de Swarm, qui ne donne pas à ses services les droits de
// changer les règles réseau du serveur.
package hostprog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/firewall"
)

const (
	Name    = "nexora_hote"
	saveDir = "/var/lib/nexora/save/pare-feu"
)

// Running dit si le programme tourne, et avec quelle image.
func Running(ctx context.Context, docker *client.Client) (image string, there bool, err error) {
	res, err := docker.ContainerInspect(ctx, Name, client.ContainerInspectOptions{})
	if errdefs.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if res.Container.State == nil || !res.Container.State.Running {
		return "", true, nil
	}
	return res.Container.Image, true, nil
}

// Start pose le programme, ou remplace celui d'une autre version. Les règles
// restent dans le noyau pendant l'échange.
func Start(ctx context.Context, docker *client.Client, image string) error {
	if _, err := docker.ContainerRemove(ctx, Name, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	pids := int64(100)
	made, err := docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: Name,
		Config: &container.Config{
			Image: image, Cmd: []string{"host"}, User: "0:0",
			Labels: map[string]string{"com.docker.stack.namespace": "nexora"},
		},
		HostConfig: &container.HostConfig{
			Binds: []string{saveDir + ":" + firewall.Dir}, NetworkMode: "host", PidMode: "host", ReadonlyRootfs: true,
			// Changer les règles réseau, et lire quel programme tient quel port.
			CapDrop: []string{"ALL"}, CapAdd: []string{"NET_ADMIN", "SYS_PTRACE", "DAC_READ_SEARCH"},
			SecurityOpt:   []string{"no-new-privileges", "apparmor=unconfined"},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyAlways},
			Resources:     container.Resources{Memory: 64 << 20, PidsLimit: &pids},
			LogConfig:     container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "2"}},
		},
	})
	if err != nil {
		return err
	}
	if _, err = docker.ContainerStart(ctx, made.ID, client.ContainerStartOptions{}); err != nil {
		_, _ = docker.ContainerRemove(context.WithoutCancel(ctx), made.ID, client.ContainerRemoveOptions{Force: true})
	}
	return err
}

// Stop rouvre tous les ports, puis retire le programme. Les réglages restent
// sur le serveur.
func Stop(ctx context.Context, docker *client.Client) error {
	_, there, err := Running(ctx, docker)
	if err != nil || !there {
		return err
	}
	// Arrêté avant d'effacer, il remettrait les règles.
	if _, err := docker.ContainerUpdate(ctx, Name, client.ContainerUpdateOptions{RestartPolicy: &container.RestartPolicy{Name: container.RestartPolicyDisabled}}); err != nil {
		return err
	}
	if _, err := Run(ctx, docker, "clear", nil); err != nil {
		return err
	}
	_, err = docker.ContainerRemove(ctx, Name, client.ContainerRemoveOptions{Force: true})
	return err
}

// Run passe une commande au programme.
func Run(ctx context.Context, docker *client.Client, command string, order any) (core.Firewall, error) {
	a, err := Ask(ctx, docker, command, order)
	return a.Firewall, err
}

// Ask rend toute la réponse du programme.
func Ask(ctx context.Context, docker *client.Client, command string, order any) (firewall.Answer, error) {
	var none firewall.Answer
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	made, err := docker.ExecCreate(ctx, Name, client.ExecCreateOptions{
		Cmd: []string{"/nexora", "firewall", command}, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return none, err
	}
	link, err := docker.ExecAttach(ctx, made.ID, client.ExecAttachOptions{})
	if err != nil {
		return none, err
	}
	defer link.Close()
	stop := context.AfterFunc(ctx, link.Close)
	defer stop()
	if err := json.NewEncoder(link.Conn).Encode(order); err != nil {
		return none, err
	}
	var out, problems bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &problems, link.Reader); err != nil {
		return none, err
	}
	var a firewall.Answer
	if err := json.Unmarshal(out.Bytes(), &a); err != nil {
		return none, fmt.Errorf("le programme hôte n'a pas répondu : %w", errors.New(strings.TrimSpace(problems.String())))
	}
	if a.Refused != "" {
		return none, core.Refusal(a.Refused)
	}
	return a, nil
}
