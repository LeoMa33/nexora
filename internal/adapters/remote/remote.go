// Package remote atteint un orchestrateur à travers son agent.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/term"
)

// silence est la durée au-delà de laquelle un flux muet est jugé coupé.
// L'agent envoie un signe de vie toutes les 15 secondes.
const silence = 40 * time.Second

type Client struct {
	conf *tls.Config
	addr string
	http *http.Client
	slow *http.Client // pour ce qui dépend d'un service extérieur
}

func New(addr string, conf *tls.Config) *Client {
	transport := &http.Transport{
		TLSClientConfig:       conf,
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 65 * time.Second,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       time.Minute,
	}
	patient := transport.Clone()
	patient.ResponseHeaderTimeout = core.SweepWait + 5*time.Second
	return &Client{conf: conf, addr: addr, http: &http.Client{Transport: transport}, slow: &http.Client{Transport: patient}}
}

var (
	_ core.ShellKeeper    = (*Client)(nil)
	_ core.EngineKeeper   = (*Client)(nil)
	_ core.ClusterReader  = (*Client)(nil)
	_ core.SecretWriter   = (*Client)(nil)
	_ core.Operator       = (*Client)(nil)
	_ core.Builder        = (*Client)(nil)
	_ core.Keeper         = (*Client)(nil)
	_ core.Writer         = (*Client)(nil)
	_ core.Importer       = (*Client)(nil)
	_ core.DomainKeeper   = (*Client)(nil)
	_ core.VaultKeeper    = (*Client)(nil)
	_ core.LocalKeeper    = (*Client)(nil)
	_ core.Bridger        = (*Client)(nil)
	_ core.ClusterKeeper  = (*Client)(nil)
	_ core.Cleaner        = (*Client)(nil)
	_ core.ShelfKeeper    = (*Client)(nil)
	_ core.Scanner        = (*Client)(nil)
	_ core.Sweeper        = (*Client)(nil)
	_ core.KubeKeeper     = (*Client)(nil)
	_ core.Mover          = (*Client)(nil)
	_ core.FirewallKeeper = (*Client)(nil)
	_ core.Observer       = (*Client)(nil)
)

// Close ferme les connexions gardées ouvertes.
func (c *Client) Close() { c.http.CloseIdleConnections(); c.slow.CloseIdleConnections() }

func (c *Client) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	return c.call(ctx, http.MethodGet, path, q, nil)
}

func (c *Client) call(ctx context.Context, method, path string, q url.Values, body io.Reader) (*http.Response, error) {
	// path est déjà échappé : le nom d'un volume Kubernetes contient un « / ».
	plain, err := url.PathUnescape(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "https", Host: c.addr, Path: plain, RawPath: path, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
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
	return nil, reason(res)
}

// reason traduit le refus d'un agent.
func reason(res *http.Response) error {
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return core.ErrLogin
	case http.StatusConflict:
		return core.ErrNotManager
	case http.StatusNotFound:
		return core.ErrNotFound
	}
	var problem struct{ Error string }
	_ = json.NewDecoder(res.Body).Decode(&problem)
	if problem.Error == "" {
		problem.Error = res.Status
	}
	if res.StatusCode == http.StatusUnprocessableEntity {
		return core.Refusal(problem.Error)
	}
	return errors.New(problem.Error)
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

func (c *Client) ReplaceSecret(ctx context.Context, id, key string, value []byte, services []string) (core.SecretChange, error) {
	return c.secret(ctx, id, "replace", core.SecretOrder{Key: key, Value: value, Services: services})
}

func (c *Client) ApplySecret(ctx context.Context, id string, services []string) (core.SecretChange, error) {
	return c.secret(ctx, id, "apply", core.SecretOrder{Services: services})
}

func (c *Client) ReadConfig(ctx context.Context, id, key string) (core.ConfigFile, error) {
	var out core.ConfigFile
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := c.get(ctx, "/v1/configs/"+url.PathEscape(id), url.Values{"key": {key}})
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *Client) WriteConfig(ctx context.Context, id string, o core.ConfigOrder) (core.SecretChange, error) {
	return send[core.SecretChange](ctx, c, http.MethodPost, "/v1/configs/"+url.PathEscape(id), o)
}

func (c *Client) secret(ctx context.Context, id, action string, order core.SecretOrder) (core.SecretChange, error) {
	var out core.SecretChange
	data, err := json.Marshal(order)
	if err != nil {
		return out, err
	}
	res, err := c.call(ctx, http.MethodPost, "/v1/secrets/"+url.PathEscape(id)+"/"+action, nil, bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func send[T any](ctx context.Context, c *Client, method, path string, in any) (T, error) {
	var out T
	data, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	res, err := c.call(ctx, method, path, nil, bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *Client) ChangeNetwork(ctx context.Context, o core.NetworkOrder) (core.NetworkChange, error) {
	return send[core.NetworkChange](ctx, c, http.MethodPost, "/v1/networks", o)
}

func (c *Client) Attachment(ctx context.Context, network, service string, in bool) (core.Attachment, error) {
	way := "out"
	if in {
		way = "in"
	}
	return fetch[core.Attachment](ctx, c, "/v1/networks/"+url.PathEscape(network)+"/"+way+"/"+url.PathEscape(service))
}

func (c *Client) DeleteNetwork(ctx context.Context, id string) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/networks/"+url.PathEscape(id), nil)
	return err
}

func (c *Client) Post(ctx context.Context, p core.Post) (core.Posted, error) {
	return send[core.Posted](ctx, c, http.MethodPost, "/v1/discord", p)
}

func (c *Client) Beat(ctx context.Context, b core.Beat) (core.Beaten, error) {
	return send[core.Beaten](ctx, c, http.MethodPost, "/v1/pulse", b)
}

func (c *Client) AskGit(ctx context.Context, q []core.GitQuery) ([]core.GitAnswer, error) {
	return send[[]core.GitAnswer](ctx, c, http.MethodPost, "/v1/git", q)
}

func (c *Client) OpenLocal(ctx context.Context, o core.LocalOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/locals", o)
	return err
}

func (c *Client) OpenRelay(ctx context.Context, o core.RelayOrder) (core.Relay, error) {
	return send[core.Relay](ctx, c, http.MethodPost, "/v1/relays", o)
}

func (c *Client) AddDoor(ctx context.Context, o core.DoorOrder) (core.KubeDoor, error) {
	return send[core.KubeDoor](ctx, c, http.MethodPost, "/v1/doors", o)
}

func (c *Client) AddPassage(ctx context.Context, p core.PassageSpec) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/passages", p)
	return err
}

func (c *Client) DropPassage(ctx context.Context, id string) error {
	space, name, _ := strings.Cut(id, "/")
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/passages/"+url.PathEscape(space)+"/"+url.PathEscape(name), nil)
	return err
}

func (c *Client) CloseLocal(ctx context.Context, port int) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/locals/"+strconv.Itoa(port), nil)
	return err
}

func (c *Client) Firewall(ctx context.Context) (core.Firewall, error) {
	return fetch[core.Firewall](ctx, c, "/v1/firewall")
}

func (c *Client) Sensor(ctx context.Context) (core.Sensor, error) {
	return fetch[core.Sensor](ctx, c, "/v1/sensor")
}

func (c *Client) TurnSensor(ctx context.Context, on bool) error {
	way := "off"
	if on {
		way = "on"
	}
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/sensor/"+way, nil)
	return err
}

func (c *Client) Traffic(ctx context.Context, emit func(core.Traffic) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	res, err := c.get(ctx, "/v1/traffic", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	guard := time.AfterFunc(silence, cancel)
	defer guard.Stop()
	dec := json.NewDecoder(res.Body)
	for {
		var t core.Traffic
		if err := dec.Decode(&t); err != nil {
			return err
		}
		guard.Reset(silence)
		if t.At.IsZero() {
			return nil
		}
		if err := emit(t); err != nil {
			return err
		}
	}
}

func (c *Client) TurnFirewall(ctx context.Context, a core.FirewallAction, o core.FirewallOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/firewall/"+string(a), o)
	return err
}

func (c *Client) SetInternet(ctx context.Context, o core.InternetOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPut, "/v1/internet", o)
	return err
}

func (c *Client) SetCallers(ctx context.Context, o core.CallersOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPut, "/v1/callers", o)
	return err
}

func (c *Client) Swarm(ctx context.Context) (core.Swarm, error) {
	return fetch[core.Swarm](ctx, c, "/v1/swarm")
}

func (c *Client) TurnCluster(ctx context.Context, a core.ClusterAction) (core.ClusterAnswer, error) {
	return send[core.ClusterAnswer](ctx, c, http.MethodPost, "/v1/swarm/"+string(a), nil)
}

func (c *Client) SetNode(ctx context.Context, id string, o core.NodeOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/nodes/"+url.PathEscape(id), o)
	return err
}

func (c *Client) DropNode(ctx context.Context, id string) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/nodes/"+url.PathEscape(id), nil)
	return err
}

func (c *Client) Waste(ctx context.Context) (core.Waste, error) {
	return send[core.Waste](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodGet, "/v1/waste", nil)
}

func (c *Client) Clean(ctx context.Context, o core.CleanOrder) (core.Cleaned, error) {
	return send[core.Cleaned](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, "/v1/waste", o)
}

func (c *Client) CreateVolume(ctx context.Context, o core.VolumeOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/volumes", o)
	return err
}

func (c *Client) DropVolume(ctx context.Context, name string) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/volumes/"+url.PathEscape(name), nil)
	return err
}

func (c *Client) RunService(ctx context.Context, id string, o core.ServiceOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/run", o)
	return err
}

func (c *Client) Draft(ctx context.Context, id string) (core.Draft, error) {
	return fetch[core.Draft](ctx, c, "/v1/services/"+url.PathEscape(id)+"/draft")
}

// SaveTask crée une tâche si id est vide.
func (c *Client) SaveTask(ctx context.Context, id string, o core.TaskOrder) (core.Created, error) {
	if id == "" {
		return send[core.Created](ctx, c, http.MethodPost, "/v1/tasks", o)
	}
	return send[core.Created](ctx, c, http.MethodPut, "/v1/tasks/"+url.PathEscape(id), o)
}

func (c *Client) TurnTask(ctx context.Context, id string, t core.TaskTurn) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/tasks/"+url.PathEscape(id)+"/"+url.PathEscape(string(t)), nil)
	return err
}

func (c *Client) CreateService(ctx context.Context, o core.DraftOrder) (core.Created, error) {
	return send[core.Created](ctx, c, http.MethodPost, "/v1/services", o)
}

func (c *Client) UpdateService(ctx context.Context, id string, o core.DraftOrder) error {
	_, err := send[struct{}](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/draft", o)
	return err
}

func (c *Client) PreviewFile(ctx context.Context, id string, d core.Draft) (core.FilePreview, error) {
	return send[core.FilePreview](ctx, c, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/preview", d)
}

func (c *Client) CreateSecret(ctx context.Context, o core.SealedOrder) (core.Created, error) {
	return send[core.Created](ctx, c, http.MethodPost, "/v1/secrets", o)
}

func (c *Client) ImageVersions(ctx context.Context, q core.ImageQuery) (core.Versions, error) {
	return send[core.Versions](ctx, c, http.MethodPost, "/v1/images/versions", q)
}

func (c *Client) AskShelf(ctx context.Context, q core.ShelfQuery) (core.ShelfAnswer, error) {
	return send[core.ShelfAnswer](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, "/v1/registry", q)
}

func (c *Client) Scan(ctx context.Context, o core.ScanOrder) (core.Scan, error) {
	return send[core.Scan](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, "/v1/scan", o)
}

func (c *Client) SweepRegistry(ctx context.Context, id string, o core.SweepOrder) (core.Sweep, error) {
	return send[core.Sweep](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/sweep", o)
}

func (c *Client) PlanMove(ctx context.Context, o core.MoveOrder) (core.MovePlan, error) {
	return send[core.MovePlan](ctx, c.patient(), http.MethodPost, "/v1/moves/plan", o)
}

func (c *Client) StartMove(ctx context.Context, o core.MoveOrder) error {
	_, err := send[struct{}](ctx, c.patient(), http.MethodPost, "/v1/moves", o)
	return err
}

func (c *Client) StepMove(ctx context.Context, o core.MoveStep) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/moves/step", o)
	return err
}

func (c *Client) patient() *Client { return &Client{addr: c.addr, http: c.slow} }

func (c *Client) LinkKube(ctx context.Context, a core.KubeAccess) error {
	_, err := send[struct{}](ctx, c, http.MethodPut, "/v1/kube", a)
	return err
}

func (c *Client) UnlinkKube(ctx context.Context) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/kube", struct{}{})
	return err
}

func (c *Client) Engine(ctx context.Context, fresh bool) (core.EngineSite, error) {
	q := url.Values{}
	if fresh {
		q.Set("fresh", "1")
	}
	var out core.EngineSite
	res, err := c.patient().get(ctx, "/v1/engine", q)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *Client) UpgradeEngine(ctx context.Context, o core.EngineOrder) error {
	_, err := send[struct{}](ctx, c.patient(), http.MethodPost, "/v1/engine", o)
	return err
}

func (c *Client) KubeSite(ctx context.Context) (core.KubeSite, error) {
	return fetch[core.KubeSite](ctx, c, "/v1/kube/site")
}

func (c *Client) TurnKube(ctx context.Context, a core.KubeAction) (core.KubeAccess, error) {
	return send[core.KubeAccess](ctx, c.patient(), http.MethodPost, "/v1/kube/"+string(a), struct{}{})
}

func (c *Client) EndScans(ctx context.Context) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/scan", struct{}{})
	return err
}

func (c *Client) Restore(ctx context.Context, id string, o core.RestoreOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/restore", o)
	return err
}

func (c *Client) Recreate(ctx context.Context, name string, auth *core.RegistryAuth) (core.Created, error) {
	return send[core.Created](ctx, c, http.MethodPost, "/v1/absent/"+name, auth)
}

func (c *Client) Forget(ctx context.Context, name string) error {
	_, err := send[struct{}](ctx, c, http.MethodDelete, "/v1/absent/"+name, nil)
	return err
}

func (c *Client) StackFile(ctx context.Context, stack string) (core.StackFile, error) {
	return fetch[core.StackFile](ctx, c, "/v1/stacks/"+stack+"/file")
}

func (c *Client) Definition(ctx context.Context, id string) (core.Definition, error) {
	return fetch[core.Definition](ctx, c, "/v1/services/"+id+"/definition")
}

func (c *Client) Redefine(ctx context.Context, id string, o core.DefinitionOrder) (core.DefinitionPlan, error) {
	return send[core.DefinitionPlan](ctx, c, http.MethodPost, "/v1/services/"+id+"/definition", o)
}

func (c *Client) PlanImport(ctx context.Context, o core.ImportOrder) (core.ImportPlan, error) {
	return send[core.ImportPlan](ctx, c.patient(), http.MethodPost, "/v1/import/plan", o)
}

func (c *Client) Import(ctx context.Context, o core.ImportOrder) (core.ImportResult, error) {
	return send[core.ImportResult](ctx, c.patient(), http.MethodPost, "/v1/import", o)
}

func npmPath(service, rest string) string {
	return "/v1/npm/" + url.PathEscape(service) + "/" + rest
}

func (c *Client) LoginNPM(ctx context.Context, service string, l core.NPMLogin) (core.NPMAccess, error) {
	return send[core.NPMAccess](ctx, c, http.MethodPost, npmPath(service, "login"), l)
}

func (c *Client) Domains(ctx context.Context, service, token string) (core.NPMState, error) {
	return send[core.NPMState](ctx, c, http.MethodPost, npmPath(service, "list"), token)
}

func (c *Client) SaveDomain(ctx context.Context, service string, o core.DomainOrder) error {
	_, err := send[struct{}](ctx, &Client{addr: c.addr, http: c.slow}, http.MethodPost, npmPath(service, "save"), o)
	return err
}

func (c *Client) SplitDomain(ctx context.Context, service string, o core.SplitOrder) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, npmPath(service, "split"), o)
	return err
}

func (c *Client) StartTrial(ctx context.Context, id string, o core.TrialOrder) (core.Created, error) {
	return send[core.Created](ctx, c, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/trial", o)
}

func (c *Client) NoteTrial(ctx context.Context, id string, t core.Trial) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/services/"+url.PathEscape(id)+"/trial/note", t)
	return err
}

func (c *Client) SwitchDomain(ctx context.Context, service, token string, id int, on bool) error {
	action := "disable/"
	if on {
		action = "enable/"
	}
	_, err := send[struct{}](ctx, c, http.MethodPost, npmPath(service, action+strconv.Itoa(id)), token)
	return err
}

func (c *Client) DropDomain(ctx context.Context, service, token string, id int) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, npmPath(service, "drop/"+strconv.Itoa(id)), token)
	return err
}

func (c *Client) Vault(ctx context.Context, password string) (core.Vault, error) {
	return send[core.Vault](ctx, c, http.MethodPost, "/v1/vault/list", password)
}

func (c *Client) Backup(ctx context.Context, o core.VaultOrder) (int64, error) {
	return send[int64](ctx, c, http.MethodPost, "/v1/vault/backup", o)
}

func (c *Client) RestoreVolume(ctx context.Context, o core.RestoreVolume) (int64, error) {
	return send[int64](ctx, c, http.MethodPost, "/v1/vault/restore", o)
}

func (c *Client) VaultStatus(ctx context.Context) (core.VaultStatus, error) {
	return fetch[core.VaultStatus](ctx, c, "/v1/vault/status")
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

func (c *Client) OpenShell(ctx context.Context, id, replica string, size core.TermSize) (core.Shell, error) {
	q := url.Values{"cols": {strconv.Itoa(int(size.Cols))}, "rows": {strconv.Itoa(int(size.Rows))}}
	d := &websocket.Dialer{TLSClientConfig: c.conf, HandshakeTimeout: 25 * time.Second, NetDialContext: (&net.Dialer{Timeout: 4 * time.Second}).DialContext}
	sh, res, err := term.Dial(ctx, d, "wss://"+c.addr+"/v1/services/"+url.PathEscape(id)+"/shell/"+url.PathEscape(replica)+"?"+q.Encode())
	switch {
	case res != nil:
		defer res.Body.Close()
		return nil, reason(res)
	case err != nil:
		return nil, fmt.Errorf("agent injoignable : %w", err)
	}
	return sh, nil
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

func (c *Client) SetKubePorts(ctx context.Context, p core.KubePorts) error {
	_, err := send[struct{}](ctx, c.patient(), http.MethodPut, "/v1/kube/ports", p)
	return err
}

func (c *Client) AskDesk(ctx context.Context, a core.DeskAsk) (core.DeskSaid, error) {
	return send[core.DeskSaid](ctx, c, http.MethodPost, "/v1/desk", a)
}

func (c *Client) AskCharts(ctx context.Context, q core.ChartQuery) (core.ChartShelf, error) {
	return send[core.ChartShelf](ctx, c.patient(), http.MethodPost, "/v1/charts", q)
}
