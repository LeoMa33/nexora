package swarm

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/clustercopy"
	"github.com/LeoMa33/nexora/internal/core"
)

var (
	_ core.ClusterKeeper = (*Reader)(nil)
	_ core.Cleaner       = (*Reader)(nil)
	_ core.ShelfKeeper   = (*Reader)(nil)
	_ core.Scanner       = (*Reader)(nil)
)

func (r *Reader) manager(ctx context.Context) (client.SystemInfoResult, error) {
	info, err := r.docker.Info(ctx, client.InfoOptions{})
	if err == nil && !info.Info.Swarm.ControlAvailable {
		err = core.ErrNotManager
	}
	return info, err
}

func (r *Reader) Swarm(ctx context.Context) (core.Swarm, error) {
	info, err := r.manager(ctx)
	if err != nil {
		return core.Swarm{}, err
	}
	res, err := r.docker.SwarmInspect(ctx, client.SwarmInspectOptions{})
	if err != nil {
		return core.Swarm{}, fmt.Errorf("lire le cluster : %w", err)
	}
	s := info.Info.Swarm
	out := core.Swarm{
		Created: res.Swarm.CreatedAt, Address: joinAddress(s), Managers: s.Managers, Workers: s.Nodes - s.Managers,
		Locked: res.Swarm.Spec.EncryptionConfig.AutoLockManagers, Root: info.Info.DockerRootDir,
	}
	out.Copies, err = r.copyCluster(ctx, info.Info.DockerRootDir, "list")
	return out, err
}

// joinAddress est l'adresse de ce manager, telle que les autres le joignent.
func joinAddress(s swarm.Info) string {
	for _, p := range s.RemoteManagers {
		if p.NodeID == s.NodeID {
			return p.Addr
		}
	}
	return s.NodeAddr + ":2377"
}

func (r *Reader) copyCluster(ctx context.Context, root, action string) ([]core.ClusterCopy, error) {
	out, err := r.once(ctx, []string{path.Join(root, "swarm") + ":" + clustercopy.From + ":ro", SaveDir + "/swarm:" + clustercopy.To}, "cluster-copy", action)
	if err != nil {
		return nil, fmt.Errorf("copier l'état de Swarm : %w", err)
	}
	var list []core.ClusterCopy
	return list, json.Unmarshal(out, &list)
}

func (r *Reader) TurnCluster(ctx context.Context, a core.ClusterAction) (core.ClusterAnswer, error) {
	none := core.ClusterAnswer{}
	r.ops.Lock()
	defer r.ops.Unlock()
	info, err := r.manager(ctx)
	if err != nil {
		return none, err
	}
	if a == core.ClusterCopyNow {
		_, err := r.copyCluster(ctx, info.Info.DockerRootDir, "make")
		return none, err
	}
	res, err := r.docker.SwarmInspect(ctx, client.SwarmInspectOptions{})
	if err != nil {
		return none, err
	}
	o := client.SwarmUpdateOptions{Version: res.Swarm.Version, Spec: res.Swarm.Spec}
	switch a {
	case core.ClusterRotateWorker:
		o.RotateWorkerToken = true
	case core.ClusterRotateManager:
		o.RotateManagerToken = true
	case core.ClusterLock:
		o.Spec.EncryptionConfig.AutoLockManagers = true
	case core.ClusterUnlock:
		o.Spec.EncryptionConfig.AutoLockManagers = false
	case core.ClusterJoinWorker, core.ClusterJoinManager, core.ClusterKey:
		o = client.SwarmUpdateOptions{}
	default:
		return none, core.Refusal("Action inconnue.")
	}
	if o.Version.Index != 0 {
		if _, err := r.docker.SwarmUpdate(ctx, o); err != nil {
			return none, fmt.Errorf("modifier le cluster : %w", err)
		}
	}
	switch a {
	case core.ClusterLock, core.ClusterKey:
		key, err := r.docker.SwarmGetUnlockKey(ctx)
		if err == nil && key.Key == "" {
			err = core.Refusal("Le cluster n'est pas verrouillé.")
		}
		return core.ClusterAnswer{Secret: key.Key}, err
	case core.ClusterUnlock:
		return none, nil
	}
	if res, err = r.docker.SwarmInspect(ctx, client.SwarmInspectOptions{}); err != nil {
		return none, err
	}
	token := res.Swarm.JoinTokens.Worker
	if a == core.ClusterJoinManager || a == core.ClusterRotateManager {
		token = res.Swarm.JoinTokens.Manager
	}
	return core.ClusterAnswer{Secret: "docker swarm join --token " + token + " " + joinAddress(info.Info.Swarm)}, nil
}

func (r *Reader) SetNode(ctx context.Context, id string, o core.NodeOrder) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	nodes, err := r.docker.NodeList(ctx, client.NodeListOptions{})
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes.Items, func(n swarm.Node) bool { return n.ID == id })
	if i < 0 {
		return core.ErrNotFound
	}
	own, err := r.nexoraNode(ctx)
	if err != nil {
		return err
	}
	if err := nodeRefusal(nodes.Items, nodes.Items[i], own, o); err != nil {
		return err
	}
	spec := nodes.Items[i].Spec
	spec.Availability = cmp.Or(swarm.NodeAvailability(o.Available), spec.Availability)
	spec.Role = cmp.Or(swarm.NodeRole(o.Role), spec.Role)
	if _, err := r.docker.NodeUpdate(ctx, id, client.NodeUpdateOptions{Version: nodes.Items[i].Version, Spec: spec}); err != nil {
		return fmt.Errorf("modifier le serveur : %w", err)
	}
	return nil
}

// nexoraNode est le serveur qui garde les données de Nexora.
func (r *Reader) nexoraNode(ctx context.Context) (string, error) {
	tasks, err := r.docker.TaskList(ctx, client.TaskListOptions{Filters: make(client.Filters).Add("service", ownStack+"_serveur").Add("desired-state", "running")})
	if err != nil {
		return "", err
	}
	for _, t := range tasks.Items {
		return t.NodeID, nil
	}
	return "", nil
}

// nodeRefusal dit pourquoi un changement casserait le cluster ou couperait
// Nexora.
func nodeRefusal(all []swarm.Node, n swarm.Node, own string, o core.NodeOrder) error {
	others := func(ok func(swarm.Node) bool) bool {
		return slices.ContainsFunc(all, func(x swarm.Node) bool { return x.ID != n.ID && x.Status.State == swarm.NodeStateReady && ok(x) })
	}
	active := func(x swarm.Node) bool { return x.Spec.Availability == swarm.NodeAvailabilityActive }
	switch {
	case o.Available == "drain" && !others(active):
		return core.Refusal("C'est le seul serveur disponible : le vider arrêterait tous vos services, Nexora compris.")
	case o.Available == "drain" && n.ID == own:
		return core.Refusal("Nexora et ses données sont sur ce serveur : le vider vous couperait de Nexora.")
	case o.Role == "worker" && n.ManagerStatus != nil && !others(func(x swarm.Node) bool { return x.ManagerStatus != nil }):
		return core.Refusal("C'est le seul serveur qui dirige le cluster : donnez d'abord ce rôle à un autre.")
	case o.Role == "worker" && n.ID == own:
		return core.Refusal("Nexora est sur ce serveur et a besoin qu'il dirige le cluster.")
	}
	return nil
}

func (r *Reader) DropNode(ctx context.Context, id string) error {
	r.ops.Lock()
	defer r.ops.Unlock()
	res, err := r.docker.NodeInspect(ctx, id, client.NodeInspectOptions{})
	if errdefs.IsNotFound(err) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	switch n := res.Node; {
	case n.Spec.Role == swarm.NodeRoleManager:
		return core.Refusal("Ce serveur dirige le cluster : retirez-lui d'abord ce rôle.")
	case n.Status.State == swarm.NodeStateReady:
		return core.Refusal("Ce serveur est encore dans le cluster. Lancez d'abord « docker swarm leave » dessus.")
	}
	_, err = r.docker.NodeRemove(ctx, id, client.NodeRemoveOptions{})
	return err
}

// Waste cherche ce que plus rien n'utilise. Une image compte comme utilisée si
// un conteneur, même arrêté, ou un service Swarm, même à zéro réplique, s'en
// sert ou s'en servait juste avant.
func (r *Reader) Waste(ctx context.Context) (core.Waste, error) {
	out := core.Waste{Images: []core.WasteImage{}, Containers: []core.WasteContainer{}}
	var (
		images     client.ImageListResult
		containers client.ContainerListResult
		disk       client.DiskUsageResult
		services   client.ServiceListResult
	)
	err := parallel(
		func() (err error) {
			// L'origine d'une image n'est donnée que par les Docker récents.
			if images, err = r.docker.ImageList(ctx, client.ImageListOptions{SharedSize: true, Identity: true}); err != nil {
				images, err = r.docker.ImageList(ctx, client.ImageListOptions{SharedSize: true})
			}
			return
		},
		func() (err error) {
			containers, err = r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Size: true})
			return
		},
		func() (err error) {
			disk, err = r.docker.DiskUsage(ctx, client.DiskUsageOptions{Images: true, Volumes: true, BuildCache: true})
			return
		},
		func() (err error) {
			services, err = r.docker.ServiceList(ctx, client.ServiceListOptions{})
			if errdefs.IsUnavailable(err) {
				err = nil // un simple exécutant ne connaît pas les services
			}
			return
		},
	)
	if err != nil {
		return out, fmt.Errorf("mesurer le disque : %w", err)
	}
	out.Cache = disk.BuildCache.Reclaimable
	out.Space = core.DiskSpace{Images: disk.Images.TotalSize, Volumes: disk.Volumes.TotalSize, Cache: disk.BuildCache.TotalSize}

	used := map[string]bool{}
	for _, c := range containers.Items {
		if idle(c) {
			w := core.WasteContainer{ID: c.ID, Image: c.Image, Size: c.SizeRw, Since: time.Unix(c.Created, 0)}
			if len(c.Names) > 0 {
				w.Name = strings.TrimPrefix(c.Names[0], "/")
			}
			out.Containers = append(out.Containers, w)
		}
		used[c.ImageID], used[c.Image] = true, true
	}
	for _, s := range services.Items {
		for _, spec := range []*swarm.ServiceSpec{&s.Spec, s.PreviousSpec} {
			if spec != nil && spec.TaskTemplate.ContainerSpec != nil {
				full := spec.TaskTemplate.ContainerSpec.Image
				name, digest, _ := strings.Cut(full, "@")
				used[full], used[name] = true, true
				if digest != "" {
					used[digest] = true
				}
			}
		}
	}
	for _, i := range images.Items {
		names := slices.Concat([]string{i.ID}, i.RepoTags)
		for _, d := range i.RepoDigests {
			_, digest, _ := strings.Cut(d, "@")
			names = append(names, d, digest)
		}
		if slices.ContainsFunc(names, func(n string) bool { return used[n] || used[strings.TrimSuffix(n, ":latest")] }) {
			continue
		}
		tags := slices.DeleteFunc(slices.Clone(i.RepoTags), func(t string) bool { return t == "<none>:<none>" })
		w := core.WasteImage{ID: i.ID, Tags: append([]string{}, tags...), Created: time.Unix(i.Created, 0), Size: i.Size - max(0, i.SharedSize)}
		w.Local = !pulled(i)
		out.Images = append(out.Images, w)
	}
	slices.SortFunc(out.Images, func(a, b core.WasteImage) int { return cmp.Compare(b.Size, a.Size) })
	slices.SortFunc(out.Containers, func(a, b core.WasteContainer) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// pulled dit si l'image vient d'un registre. Dans le doute, elle est tenue pour
// construite ici : la supprimer pourrait la perdre.
func pulled(i image.Summary) bool {
	if i.Descriptor == nil {
		// Le stockage classique ne note une empreinte de registre qu'après un échange.
		return len(i.RepoDigests) > 0
	}
	return slices.ContainsFunc(i.Manifests, func(m image.ManifestSummary) bool {
		return m.ImageData != nil && m.ImageData.Identity != nil && len(m.ImageData.Identity.Pull) > 0
	})
}

// idle reconnaît un conteneur arrêté dont personne ne s'occupe : ni un projet
// Compose, qui le relancera, ni Swarm, qui garde les siens pour leurs logs.
func idle(c container.Summary) bool {
	stopped := c.State == container.StateExited || c.State == container.StateDead || c.State == container.StateCreated
	return stopped && c.Labels[labelProject] == "" && c.Labels[labelService] == "" && c.Labels[labelStack] != ownStack
}

// Clean ne supprime que ce que Waste propose encore à cet instant.
func (r *Reader) Clean(ctx context.Context, o core.CleanOrder) (core.Cleaned, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	out := core.Cleaned{Failed: []string{}}
	now, err := r.Waste(ctx)
	if err != nil {
		return out, err
	}
	for _, c := range now.Containers {
		if !slices.Contains(o.Containers, c.ID) {
			continue
		}
		if _, err := r.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			out.Failed = append(out.Failed, c.Name+" : "+err.Error())
			continue
		}
		out.Freed += c.Size
	}
	before := r.imageSpace(ctx)
	for _, i := range now.Images {
		if !slices.Contains(o.Images, i.ID) {
			continue
		}
		if err := r.dropImage(ctx, i); err != nil {
			out.Failed = append(out.Failed, cmp.Or(strings.Join(i.Tags, ", "), "image sans nom")+" : "+err.Error())
		}
	}
	if o.Cache {
		res, err := r.docker.BuildCachePrune(ctx, client.BuildCachePruneOptions{All: true})
		if err != nil {
			out.Failed = append(out.Failed, "cache de construction : "+err.Error())
		}
		out.Freed += int64(res.Report.SpaceReclaimed)
	}
	out.Freed += max(0, before-r.imageSpace(ctx))
	return out, nil
}

// dropImage retire les noms un par un : l'image part avec le dernier, et Docker
// refuse si un conteneur s'en sert depuis.
func (r *Reader) dropImage(ctx context.Context, i core.WasteImage) error {
	names, force := i.Tags, false
	if len(names) == 0 {
		// Sans nom, seules des empreintes de registre la retiennent encore.
		names, force = []string{i.ID}, true
	}
	for _, name := range names {
		if _, err := r.docker.ImageRemove(ctx, name, client.ImageRemoveOptions{Force: force, PruneChildren: true}); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (r *Reader) imageSpace(ctx context.Context) int64 {
	res, _ := r.docker.DiskUsage(ctx, client.DiskUsageOptions{Images: true})
	return res.Images.TotalSize
}
