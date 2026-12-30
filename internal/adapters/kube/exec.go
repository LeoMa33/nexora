package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// Canaux du protocole « channel.k8s.io » : le premier octet de chaque message.
const (
	chanIn = iota // vers le programme
	chanOut
	chanErr
	chanEnd
	chanSize

	// Chaque message part d'un bloc. Coupé en deux par la bibliothèque, sa suite
	// n'aurait plus d'octet de canal et le cluster la prendrait pour autre chose.
	piece = 16 << 10
)

// run lance un programme dans un conteneur, lui envoie input et rend ce qu'il
// écrit. La bibliothèque de Kubernetes ne sait pas emprunter le passage de
// Nexora pour cela, d'où cette connexion faite main.
func (s *session) run(ctx context.Context, ns, pod, container string, cmd []string, input []byte, limit int64) ([]byte, error) {
	c, err := s.launch(ctx, ns, pod, url.Values{"container": {container}, "command": cmd, "stdin": {"true"}, "stdout": {"true"}, "stderr": {"true"}})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetReadLimit(limit)
	for rest := input; len(rest) > 0; {
		n := min(piece, len(rest))
		if err := c.WriteMessage(websocket.BinaryMessage, append([]byte{chanIn}, rest[:n]...)); err != nil {
			return nil, err
		}
		rest = rest[n:]
	}
	var out, problem bytes.Buffer
	for {
		_, msg, err := c.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("programme interrompu dans %s : %w", pod, err)
		}
		if len(msg) == 0 {
			continue
		}
		switch msg[0] {
		case chanOut:
			if out.Write(msg[1:]); int64(out.Len()) > limit {
				return nil, errors.New("réponse trop longue")
			}
		case chanErr:
			if problem.Len() < 4096 {
				problem.Write(msg[1:])
			}
		case chanEnd:
			var end metav1.Status
			if err := json.Unmarshal(msg[1:], &end); err == nil && end.Status != metav1.StatusSuccess {
				return nil, fmt.Errorf("%s : %.300s", end.Message, problem.String())
			}
			return out.Bytes(), nil
		}
	}
}

// launch ouvre la connexion vers un programme lancé dans un pod.
func (s *session) launch(ctx context.Context, ns, pod string, q url.Values) (*websocket.Conn, error) {
	dialer, header, err := wire(s.conf)
	if err != nil {
		return nil, err
	}
	at := "wss" + s.conf.Host[len("https"):] + "/api/v1/namespaces/" + url.PathEscape(ns) + "/pods/" + url.PathEscape(pod) + "/exec?" + q.Encode()
	c, res, err := dialer.DialContext(ctx, at, header)
	if err != nil && res != nil {
		return nil, fmt.Errorf("le cluster refuse de lancer un programme dans %s (%s) : %w", pod, res.Status, err)
	}
	return c, err
}

func wire(conf *rest.Config) (*websocket.Dialer, http.Header, error) {
	t := conf.TLSClientConfig
	secure := &tls.Config{ServerName: t.ServerName, MinVersion: tls.VersionTLS12}
	if len(t.CAData) > 0 {
		secure.RootCAs = x509.NewCertPool()
		if !secure.RootCAs.AppendCertsFromPEM(t.CAData) {
			return nil, nil, errors.New("certificat du cluster illisible")
		}
	}
	if len(t.CertData) > 0 {
		pair, err := tls.X509KeyPair(t.CertData, t.KeyData)
		if err != nil {
			return nil, nil, err
		}
		secure.Certificates = []tls.Certificate{pair}
	}
	header := http.Header{}
	if conf.BearerToken != "" {
		header.Set("Authorization", "Bearer "+conf.BearerToken)
	}
	return &websocket.Dialer{NetDialContext: conf.Dial, TLSClientConfig: secure, HandshakeTimeout: 15 * time.Second, WriteBufferSize: 2 * piece,
		Subprotocols: []string{"v5.channel.k8s.io", "v4.channel.k8s.io"}}, header, nil
}

// alive trouve un pod dont le conteneur principal tourne.
func (s *session) alive(ctx context.Context, l load) (corev1.Pod, string, bool, error) {
	list, err := s.api.CoreV1().Pods(l.ns).List(ctx, metav1.ListOptions{LabelSelector: l.selector})
	if err != nil {
		return corev1.Pod{}, "", false, refusalOf(err)
	}
	name := mainContainer(l.template).Name
	for _, p := range list.Items {
		if runs(p, name) {
			return p, name, true, nil
		}
	}
	return corev1.Pod{}, "", false, nil
}

func runs(p corev1.Pod, container string) bool {
	for _, c := range p.Status.ContainerStatuses {
		if c.Name == container && c.State.Running != nil && p.DeletionTimestamp == nil {
			return true
		}
	}
	return false
}
