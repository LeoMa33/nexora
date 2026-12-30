// Package remote lit un orchestrateur à travers son agent.
package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

// silence est la durée au-delà de laquelle un flux muet est jugé coupé.
// L'agent envoie un signe de vie toutes les 15 secondes.
const silence = 40 * time.Second

type Client struct {
	addr string
	http *http.Client
}

func New(addr string, conf *tls.Config) *Client {
	return &Client{addr: addr, http: &http.Client{Transport: &http.Transport{
		TLSClientConfig:       conf,
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       time.Minute,
	}}}
}

var _ core.ClusterReader = (*Client)(nil)

// Close ferme les connexions gardées ouvertes.
func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	u := url.URL{Scheme: "https", Host: c.addr, Path: path, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent injoignable : %w", err)
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusConflict:
		return nil, core.ErrNotManager
	case http.StatusNotFound:
		return nil, core.ErrNotFound
	}
	var body struct{ Error string }
	_ = json.NewDecoder(res.Body).Decode(&body)
	if body.Error == "" {
		body.Error = res.Status
	}
	return nil, errors.New(body.Error)
}

func fetch[T any](ctx context.Context, c *Client, path string) (T, error) {
	var out T
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := c.get(ctx, path, nil)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *Client) Cluster(ctx context.Context) (core.Cluster, error) {
	return fetch[core.Cluster](ctx, c, "/v1/cluster")
}

func (c *Client) Report(ctx context.Context) (core.NodeReport, error) {
	return fetch[core.NodeReport](ctx, c, "/v1/report")
}

func (c *Client) Logs(ctx context.Context, id string, opts core.LogOptions, emit func(core.LogLine) error) error {
	q := url.Values{"tail": {strconv.Itoa(opts.Tail)}}
	if opts.Follow {
		q.Set("follow", "1")
	}
	res, err := c.get(ctx, "/v1/services/"+url.PathEscape(id)+"/logs", q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	dec := json.NewDecoder(res.Body)
	for dec.More() {
		var line core.LogLine
		if err := dec.Decode(&line); err != nil {
			return err
		}
		if err := emit(line); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) Watch(ctx context.Context, changed func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	res, err := c.get(ctx, "/v1/events", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	guard := time.AfterFunc(silence, cancel)
	defer guard.Stop()
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		guard.Reset(silence)
		if lines.Text() != `"alive"` {
			changed()
		}
	}
	return errors.New("flux de l'agent interrompu")
}
