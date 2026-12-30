// Package hostrun lance une commande sur le serveur depuis un conteneur
// jetable, le seul à en avoir le droit.
package hostrun

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
)

// Root est la racine du serveur, vue du conteneur.
const Root = "/host"

// Run lance une commande. Elle change pour les tests.
type Run func(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error)

// Enter lance une commande du serveur comme si elle y avait été tapée.
func Enter(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "/usr/bin/nsenter", append([]string{"-t", "1", "-m", "-u", "-i", "-n", "--"}, args...)...)
	c.Dir, c.Stdin = "/", stdin
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C"}
	c.SysProcAttr = &syscall.SysProcAttr{Chroot: Root}
	var problems bytes.Buffer
	c.Stderr = &problems
	out, err := c.Output()
	if err != nil {
		err = fmt.Errorf("%s : %w (%s)", args[0], err, Last(problems.String()))
	}
	return out, err
}

// Last garde les trois dernières lignes d'un texte.
func Last(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-3):], " ; ")
}
