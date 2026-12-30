package registry

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LeoMa33/nexora/internal/core"
)

const (
	github      = "ghcr.io"
	maxRepos    = 500
	maxRead     = 400 // versions dont le contenu est lu
	patience    = 90 * time.Second
	manifestsOK = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

// shelf parle à un registre. Les adresses des interfaces changent dans les essais.
type shelf struct {
	client *http.Client
	auth   core.RegistryAuth
	api    string // GitHub
	hub    string // Docker Hub
	base   string // registre lui-même
	known  []string
}

// ServeShelf lit une demande, interroge le registre et écrit la réponse.
func ServeShelf(ctx context.Context, in io.Reader, out io.Writer) error {
	var q core.ShelfQuery
	if err := json.NewDecoder(in).Decode(&q); err != nil {
		return fmt.Errorf("lire la demande : %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	s := &shelf{
		client: &http.Client{Timeout: 20 * time.Second}, auth: q.Auth, known: q.Known,
		api: "https://api.github.com", hub: "https://hub.docker.com", base: "https://" + q.Auth.Host,
	}
	if q.Auth.Host == Hub {
		s.base = "https://" + hubHost
	}
	return json.NewEncoder(out).Encode(s.answer(ctx, q))
}

func (s *shelf) answer(ctx context.Context, q core.ShelfQuery) core.ShelfAnswer {
	var a core.ShelfAnswer
	var err error
	switch q.Action {
	case "look":
		a.Shelf, err = s.look(ctx)
	case "versions":
		a.Page, err = s.versions(ctx, q.Repo)
	case "delete":
		a.Cleaned, err = s.remove(ctx, q)
	default:
		err = errors.New("demande inconnue")
	}
	var said core.Refusal
	switch {
	case errors.As(err, &said):
		a.Refused = said.Error()
	case errors.Is(err, context.DeadlineExceeded):
		a.Refused = "Le registre " + s.auth.Host + " met trop de temps à répondre."
	case err != nil:
		a.Refused = "Le registre " + s.auth.Host + " ne répond pas, ou sa réponse est illisible."
	}
	return a
}

// ask envoie une demande à l'interface de GitHub ou de Docker Hub.
func (s *shelf) ask(ctx context.Context, method, address, bearer string, body, into any) (*http.Response, error) {
	var data io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		data = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, data)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "nexora")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 300 && into != nil {
		return res, json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(into)
	}
	return res, nil
}

func (s *shelf) look(ctx context.Context) (core.RegistryShelf, error) {
	out := core.RegistryShelf{Repos: []core.ShelfRepo{}, Rights: []string{}, Notes: []string{}}
	var err error
	switch s.auth.Host {
	case github:
		err = s.lookGitHub(ctx, &out)
	case Hub:
		err = s.lookHub(ctx, &out)
	default:
		err = s.lookCatalog(ctx, &out)
	}
	if err != nil {
		return out, err
	}
	for _, k := range s.known {
		if !slices.ContainsFunc(out.Repos, func(r core.ShelfRepo) bool { return r.Path == k }) {
			out.Repos = append(out.Repos, core.ShelfRepo{Path: k})
		}
	}
	slices.SortFunc(out.Repos, func(a, b core.ShelfRepo) int {
		return cmp.Or(b.Updated.Compare(a.Updated), cmp.Compare(a.Path, b.Path))
	})
	return out, nil
}

// GitHub

type ghPackage struct {
	Name       string    `json:"name"`
	Visibility string    `json:"visibility"`
	Updated    time.Time `json:"updated_at"`
	Count      int       `json:"version_count"`
	Owner      struct {
		Login string `json:"login"`
	} `json:"owner"`
}

type ghVersion struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Created  time.Time `json:"created_at"`
	Metadata struct {
		Container struct {
			Tags []string `json:"tags"`
		} `json:"container"`
	} `json:"metadata"`
}

// ghMe donne le compte et les droits du jeton. known est faux si le jeton est
// d'une forme qui ne les annonce pas.
func (s *shelf) ghMe(ctx context.Context) (login string, scopes []string, err error) {
	var me struct {
		Login string `json:"login"`
	}
	res, err := s.ask(ctx, http.MethodGet, s.api+"/user", s.auth.Password, nil, &me)
	if err != nil {
		return "", nil, err
	}
	if res.StatusCode == http.StatusUnauthorized {
		return "", nil, core.Refusal("GitHub refuse ce jeton. Il a peut-être expiré.")
	}
	for _, x := range strings.Split(res.Header.Get("X-OAuth-Scopes"), ",") {
		if x = strings.TrimSpace(x); x != "" {
			scopes = append(scopes, x)
		}
	}
	return strings.ToLower(me.Login), scopes, nil
}

func (s *shelf) lookGitHub(ctx context.Context, out *core.RegistryShelf) error {
	_, scopes, err := s.ghMe(ctx)
	if err != nil {
		return err
	}
	write := slices.Contains(scopes, "write:packages")
	if !write && !slices.Contains(scopes, "read:packages") {
		out.Notes = append(out.Notes, "Ce jeton ne permet pas de lister vos images. Il faut un jeton « classic » de GitHub avec le droit read:packages, et delete:packages pour supprimer d'anciennes versions.")
		return nil
	}
	out.Rights = append(out.Rights, "lire")
	if write {
		out.Rights = append(out.Rights, "publier")
	}
	if slices.Contains(scopes, "delete:packages") {
		out.Rights = append(out.Rights, "supprimer")
	}
	from := []string{s.api + "/user/packages"}
	var orgs []struct {
		Login string `json:"login"`
	}
	// Sans le droit de lire les organisations, seules les images du compte sortent.
	if res, err := s.ask(ctx, http.MethodGet, s.api+"/user/orgs?per_page=100", s.auth.Password, nil, &orgs); err == nil && res.StatusCode == http.StatusOK {
		for _, o := range orgs {
			from = append(from, s.api+"/orgs/"+url.PathEscape(o.Login)+"/packages")
		}
	}
	for i, address := range from {
		for page := 1; len(out.Repos) < maxRepos; page++ {
			var list []ghPackage
			res, err := s.ask(ctx, http.MethodGet, address+"?package_type=container&per_page=100&page="+strconv.Itoa(page), s.auth.Password, nil, &list)
			if err != nil {
				return err
			}
			if res.StatusCode != http.StatusOK {
				if i == 0 {
					return core.Refusal("GitHub a refusé de donner la liste des images (" + res.Status + ").")
				}
				break
			}
			for _, p := range list {
				out.Repos = append(out.Repos, core.ShelfRepo{
					Path: strings.ToLower(p.Owner.Login) + "/" + p.Name, Private: p.Visibility != "public", Updated: p.Updated, Versions: p.Count,
				})
			}
			if len(list) < 100 {
				break
			}
		}
	}
	return nil
}

func (s *shelf) ghBase(login, repo string) string {
	owner, name, _ := strings.Cut(repo, "/")
	where := "/orgs/" + url.PathEscape(owner)
	if strings.EqualFold(owner, login) {
		where = "/user"
	}
	return s.api + where + "/packages/container/" + url.PathEscape(name) + "/versions"
}

// ghVersions lit les versions d'une image. ok est faux si le jeton ne le permet pas.
func (s *shelf) ghVersions(ctx context.Context, repo string) (list []published, base string, scopes []string, ok, partial bool, err error) {
	login, scopes, err := s.ghMe(ctx)
	if err != nil {
		return nil, "", nil, false, false, err
	}
	base = s.ghBase(login, repo)
	for page := 1; ; page++ {
		var got []ghVersion
		res, err := s.ask(ctx, http.MethodGet, base+"?per_page=100&page="+strconv.Itoa(page), s.auth.Password, nil, &got)
		if err != nil {
			return nil, "", nil, false, false, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, "", scopes, false, false, nil
		}
		for _, v := range got {
			list = append(list, published{id: strconv.FormatInt(v.ID, 10), digest: v.Name, tags: v.Metadata.Container.Tags, created: v.Created})
		}
		if len(got) < 100 {
			return list, base, scopes, true, false, nil
		}
		if len(list) >= maxRead {
			return list, base, scopes, true, true, nil
		}
	}
}

// Docker Hub

func (s *shelf) hubToken(ctx context.Context) (string, error) {
	var got struct {
		Token string `json:"access_token"`
	}
	res, err := s.ask(ctx, http.MethodPost, s.hub+"/v2/auth/token", "", map[string]string{"identifier": s.auth.Username, "secret": s.auth.Password}, &got)
	if err != nil {
		return "", err
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return "", core.Refusal("Docker Hub limite les demandes. Réessayez dans quelques minutes.")
	}
	if got.Token == "" {
		return "", core.Refusal("Docker Hub refuse cet identifiant ou ce jeton.")
	}
	return got.Token, nil
}

const hubHand = "Docker Hub ne propose pas la suppression aux autres logiciels : elle se fait sur son site."

func (s *shelf) lookHub(ctx context.Context, out *core.RegistryShelf) error {
	token, err := s.hubToken(ctx)
	if err != nil {
		return err
	}
	out.Rights = append(out.Rights, "lire")
	out.Notes = append(out.Notes, hubHand)
	for page := 1; len(out.Repos) < maxRepos; page++ {
		var got struct {
			Next    string `json:"next"`
			Results []struct {
				Name      string    `json:"name"`
				Namespace string    `json:"namespace"`
				Private   bool      `json:"is_private"`
				Updated   time.Time `json:"last_updated"`
			} `json:"results"`
		}
		res, err := s.ask(ctx, http.MethodGet, s.hub+"/v2/namespaces/"+url.PathEscape(s.auth.Username)+"/repositories?page_size=100&page="+strconv.Itoa(page), token, nil, &got)
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK {
			out.Notes = append(out.Notes, "Docker Hub n'a pas donné la liste de vos images ("+res.Status+").")
			return nil
		}
		for _, r := range got.Results {
			out.Repos = append(out.Repos, core.ShelfRepo{Path: cmp.Or(r.Namespace, s.auth.Username) + "/" + r.Name, Private: r.Private, Updated: r.Updated})
		}
		if got.Next == "" {
			return nil
		}
	}
	return nil
}

func (s *shelf) hubVersions(ctx context.Context, repo string) (core.ShelfPage, error) {
	out := core.ShelfPage{Versions: []core.ShelfVersion{}, Note: hubHand, Link: "https://hub.docker.com/r/" + repo + "/tags"}
	token, err := s.hubToken(ctx)
	if err != nil {
		return out, err
	}
	owner, name, _ := strings.Cut(repo, "/")
	at := map[string]int{}
	for page := 1; ; page++ {
		var got struct {
			Next    string `json:"next"`
			Results []struct {
				Name    string    `json:"name"`
				Size    int64     `json:"full_size"`
				Updated time.Time `json:"last_updated"`
				Digest  string    `json:"digest"`
				Images  []struct {
					Arch   string `json:"architecture"`
					OS     string `json:"os"`
					Digest string `json:"digest"`
					Size   int64  `json:"size"`
				} `json:"images"`
			} `json:"results"`
		}
		res, err := s.ask(ctx, http.MethodGet, s.hub+"/v2/namespaces/"+url.PathEscape(owner)+"/repositories/"+url.PathEscape(name)+"/tags?page_size=100&page="+strconv.Itoa(page), token, nil, &got)
		if err != nil {
			return out, err
		}
		if res.StatusCode != http.StatusOK {
			return out, core.Refusal("Image introuvable, ou identifiants refusés par le registre.")
		}
		for _, t := range got.Results {
			if i, ok := at[t.Digest]; ok && t.Digest != "" {
				out.Versions[i].Tags = append(out.Versions[i].Tags, t.Name)
				continue
			}
			v := core.ShelfVersion{ID: t.Name, Tags: []string{t.Name}, Digest: t.Digest, Created: t.Updated, Platforms: []string{}, Parts: []string{}}
			for _, i := range t.Images {
				v.Size += i.Size
				v.Parts = append(v.Parts, i.Digest)
				if i.Arch != "" && i.Arch != "unknown" {
					v.Platforms = append(v.Platforms, i.OS+"/"+i.Arch)
				}
			}
			v.Size = cmp.Or(v.Size, t.Size)
			at[t.Digest] = len(out.Versions)
			out.Versions = append(out.Versions, v)
		}
		if got.Next == "" {
			return out, nil
		}
		if len(out.Versions) >= maxRead {
			out.Partial = true
			return out, nil
		}
	}
}

// Registre ordinaire

func (s *shelf) lookCatalog(ctx context.Context, out *core.RegistryShelf) error {
	next, err := url.Parse(s.base + "/v2/_catalog?n=200")
	if err != nil {
		return err
	}
	ses := s.session()
	// D'abord les identifiants seuls : un registre peut les accepter sans
	// donner sa liste.
	home, err := url.Parse(s.base + "/v2/")
	if err != nil {
		return err
	}
	if _, err := ses.get(ctx, home, nil); err != nil {
		return core.Refusal("Le registre " + s.auth.Host + " refuse ces identifiants, ou ne répond pas.")
	}
	out.Rights = append(out.Rights, "lire")
	ses = s.session()
	for next != nil && len(out.Repos) < maxRepos {
		var got struct{ Repositories []string }
		link, err := ses.get(ctx, next, &got)
		if err != nil {
			out.Notes = append(out.Notes, "Ce registre ne donne pas la liste de ses images : seules celles de vos services sont affichées.")
			return nil
		}
		for _, r := range got.Repositories {
			out.Repos = append(out.Repos, core.ShelfRepo{Path: r, Private: true})
		}
		if next, err = follow(next, link); err != nil {
			return err
		}
	}
	s.hollow(ctx, out.Repos)
	return nil
}

// hollow repère les images sans aucune étiquette : le registre garde leur nom
// après la suppression de leurs versions.
func (s *shelf) hollow(ctx context.Context, repos []core.ShelfRepo) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i := range repos {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			u, err := url.Parse(s.base + "/v2/" + repos[i].Path + "/tags/list?n=1")
			if err != nil {
				return
			}
			var got struct{ Tags []string }
			_, err = s.session().get(ctx, u, &got)
			repos[i].Empty = err == nil && len(got.Tags) == 0
		})
	}
	wg.Wait()
}

func (s *shelf) session() *session { return &session{client: s.client, auth: &s.auth} }

// Contenu des images

type published struct {
	id, digest string
	tags       []string
	created    time.Time
}

type manifest struct {
	Digest string `json:"-"`
	Config struct {
		Digest string `json:"digest"`
		Size   int64  `json:"size"`
	} `json:"config"`
	Layers []struct {
		Digest string `json:"digest"`
		Size   int64  `json:"size"`
	} `json:"layers"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform struct {
			Arch string `json:"architecture"`
			OS   string `json:"os"`
		} `json:"platform"`
	} `json:"manifests"`
}

func (s *shelf) manifests(ctx context.Context, ses *session, repo string, refs []string) map[string]manifest {
	out := map[string]manifest{}
	var lock sync.Mutex
	var group sync.WaitGroup
	turn := make(chan struct{}, 8)
	for _, ref := range refs {
		group.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			var m manifest
			own := *ses // chaque lecture garde son propre jeton si le premier expire
			digest, err := own.manifest(ctx, s.base+"/v2/"+repo+"/manifests/"+ref, &m)
			if err == nil {
				m.Digest = digest
				lock.Lock()
				out[ref] = m
				lock.Unlock()
			}
		})
	}
	group.Wait()
	return out
}

// signature est le nom que prennent les signatures d'une image.
var signature = regexp.MustCompile(`^sha256-([0-9a-f]{64})(\.\w+)?$`)

// group réunit les architectures et les signatures d'une même image. unread
// compte les versions illisibles : leur absence interdit de juger les autres.
func group(list []published, read map[string]manifest) (out []core.ShelfVersion, unread int) {
	parent := map[string]string{}
	for _, p := range list {
		m, ok := read[p.digest]
		if !ok {
			unread++
		}
		for _, c := range m.Manifests {
			parent[c.Digest] = p.digest
		}
	}
	for _, p := range list {
		for _, t := range p.tags {
			if m := signature.FindStringSubmatch(t); m != nil && len(p.tags) == 1 {
				parent[p.digest] = "sha256:" + m[1]
			}
		}
	}
	present := map[string]bool{}
	for _, p := range list {
		present[p.digest] = true
	}
	out = []core.ShelfVersion{}
	for _, p := range list {
		if up := parent[p.digest]; present[up] && up != p.digest && (len(p.tags) == 0 || signature.MatchString(p.tags[0])) {
			continue
		}
		v := core.ShelfVersion{ID: p.id, Tags: p.tags, Digest: p.digest, Created: p.created, Platforms: []string{}, Parts: []string{}}
		if v.Tags == nil {
			v.Tags = []string{}
		}
		Sort(v.Tags)
		blobs := map[string]int64{}
		weigh := func(m manifest) {
			blobs[m.Config.Digest] = m.Config.Size
			for _, l := range m.Layers {
				blobs[l.Digest] = l.Size
			}
		}
		m := read[p.digest]
		weigh(m)
		for _, c := range m.Manifests {
			v.Parts = append(v.Parts, c.Digest)
			weigh(read[c.Digest])
			if a := c.Platform.Arch; a != "" && a != "unknown" {
				v.Platforms = append(v.Platforms, c.Platform.OS+"/"+a)
			}
		}
		for _, x := range list {
			if parent[x.digest] == p.digest && !slices.Contains(v.Parts, x.digest) {
				v.Parts = append(v.Parts, x.digest)
			}
		}
		for _, n := range blobs {
			v.Size += n
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b core.ShelfVersion) int { return b.Created.Compare(a.Created) })
	return out, unread
}

const unsure = "Le contenu de certaines versions n'a pas pu être lu. La suppression est fermée, car une version peut dépendre d'une autre."

func (s *shelf) versions(ctx context.Context, repo string) (core.ShelfPage, error) {
	switch s.auth.Host {
	case Hub:
		return s.hubVersions(ctx, repo)
	case github:
		list, _, scopes, ok, partial, err := s.ghVersions(ctx, repo)
		if err != nil {
			return core.ShelfPage{}, err
		}
		if !ok {
			break
		}
		out := core.ShelfPage{Partial: partial}
		read, err := s.readAll(ctx, repo, list)
		if err != nil {
			return out, err
		}
		var unread int
		out.Versions, unread = group(list, read)
		switch {
		case unread > 0 || partial:
			out.Note = unsure
		case !slices.Contains(scopes, "delete:packages"):
			out.Note = "Pour supprimer d'anciennes versions, le jeton GitHub doit aussi avoir le droit delete:packages."
		default:
			out.CanDelete = true
		}
		return out, nil
	}
	return s.plainVersions(ctx, repo)
}

func (s *shelf) readAll(ctx context.Context, repo string, list []published) (map[string]manifest, error) {
	refs := []string{}
	for _, p := range list {
		refs = append(refs, p.digest)
	}
	ses, _, err := s.open(ctx, repo)
	if err != nil {
		return nil, err
	}
	return s.manifests(ctx, ses, repo, refs), nil
}

// open se connecte à une image et lit ses étiquettes.
func (s *shelf) open(ctx context.Context, repo string) (*session, core.Versions, error) {
	tags, ses := core.Versions{}, s.session()
	next, err := url.Parse(s.base + "/v2/" + repo + "/tags/list?n=1000")
	if err != nil {
		return nil, tags, err
	}
	for next != nil {
		var body struct{ Tags []string }
		link, err := ses.get(ctx, next, &body)
		if err != nil {
			return nil, tags, err
		}
		tags.Versions = append(tags.Versions, body.Tags...)
		if len(tags.Versions) >= maxTags {
			tags.Partial = true
			break
		}
		if next, err = follow(next, link); err != nil {
			return nil, tags, err
		}
	}
	return ses, tags, nil
}

func (s *shelf) plainVersions(ctx context.Context, repo string) (core.ShelfPage, error) {
	out := core.ShelfPage{Versions: []core.ShelfVersion{}}
	ses, tags, err := s.open(ctx, repo)
	if err != nil {
		return out, err
	}
	Sort(tags.Versions)
	if len(tags.Versions) > maxRead {
		tags.Versions, tags.Partial = tags.Versions[:maxRead], true
	}
	out.Partial = tags.Partial
	byTag := s.manifests(ctx, ses, repo, tags.Versions)
	list, read, children := []published{}, map[string]manifest{}, []string{}
	for _, t := range tags.Versions {
		m, ok := byTag[t]
		if !ok || m.Digest == "" {
			continue
		}
		if i := slices.IndexFunc(list, func(p published) bool { return p.digest == m.Digest }); i >= 0 {
			list[i].tags = append(list[i].tags, t)
			continue
		}
		read[m.Digest] = m
		list = append(list, published{id: m.Digest, digest: m.Digest, tags: []string{t}})
		for _, c := range m.Manifests {
			children = append(children, c.Digest)
		}
	}
	slices.Sort(children)
	for d, m := range s.manifests(ctx, ses, repo, slices.Compact(children)) {
		read[d] = m
	}
	s.date(ctx, ses, repo, list, read)
	out.Versions, _ = group(list, read)
	if out.CanDelete = s.auth.Host != github; out.CanDelete {
		out.Note = "Sur ce registre, la place est rendue après son propre nettoyage (garbage-collect)."
	} else {
		out.Note = "Pour supprimer d'anciennes versions, il faut un jeton « classic » de GitHub avec les droits read:packages et delete:packages."
	}
	return out, nil
}

// date lit le jour de construction, que seule la configuration de l'image donne.
func (s *shelf) date(ctx context.Context, ses *session, repo string, list []published, read map[string]manifest) {
	var group sync.WaitGroup
	turn := make(chan struct{}, 8)
	for i := range list {
		m := read[list[i].digest]
		for _, c := range m.Manifests {
			if m.Config.Digest == "" {
				m = read[c.Digest]
			}
		}
		if m.Config.Digest == "" {
			continue
		}
		group.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			var conf struct{ Created time.Time }
			own := *ses
			if u, err := url.Parse(s.base + "/v2/" + repo + "/blobs/" + m.Config.Digest); err == nil {
				if _, err := own.get(ctx, u, &conf); err == nil {
					list[i].created = conf.Created
				}
			}
		})
	}
	group.Wait()
}

// remove relit le registre avant de supprimer : une version a pu changer de
// contenu, ou être prise par un service.
func (s *shelf) remove(ctx context.Context, q core.ShelfQuery) (core.Cleaned, error) {
	out := core.Cleaned{Failed: []string{}}
	page, err := s.versions(ctx, q.Repo)
	if err != nil {
		return out, err
	}
	if !page.CanDelete {
		return out, core.Refusal(cmp.Or(page.Note, "Ce registre ne permet pas de supprimer des versions."))
	}
	keep := func(v core.ShelfVersion) bool {
		return slices.ContainsFunc(append(append([]string{v.Digest}, v.Tags...), v.Parts...), func(x string) bool { return slices.Contains(q.Keep, x) })
	}
	gone := func(v core.ShelfVersion) bool { return slices.Contains(q.IDs, v.ID) }
	stay := map[string]bool{} // empreintes dont une version gardée a besoin
	for _, v := range page.Versions {
		if gone(v) && keep(v) {
			return out, core.Refusal("Un service utilise encore la version " + label(v) + ". Rien n'a été supprimé.")
		}
		if !gone(v) {
			for _, p := range append(v.Parts, v.Digest) {
				stay[p] = true
			}
		}
	}
	drop, err := s.dropper(ctx, q.Repo)
	if err != nil {
		return out, err
	}
	for _, v := range page.Versions {
		if !gone(v) {
			continue
		}
		if err := drop(ctx, v.Digest); err != nil {
			out.Failed = append(out.Failed, label(v)+" : "+err.Error())
			continue
		}
		out.Freed += v.Size
		for _, p := range v.Parts {
			if !stay[p] {
				// Une architecture restée seule ne gêne rien : le prochain nettoyage la reprendra.
				_ = drop(ctx, p)
			}
		}
	}
	return out, nil
}

func label(v core.ShelfVersion) string {
	if len(v.Tags) > 0 {
		return v.Tags[0]
	}
	return strings.TrimPrefix(v.Digest, "sha256:")[:min(12, max(0, len(v.Digest)-7))]
}

func (s *shelf) dropper(ctx context.Context, repo string) (func(context.Context, string) error, error) {
	if s.auth.Host == github {
		list, base, _, ok, _, err := s.ghVersions(ctx, repo)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, core.Refusal("GitHub refuse l'accès aux versions de cette image.")
		}
		return func(ctx context.Context, digest string) error {
			i := slices.IndexFunc(list, func(p published) bool { return p.digest == digest })
			if i < 0 {
				return errors.New("version introuvable")
			}
			res, err := s.ask(ctx, http.MethodDelete, base+"/"+list[i].id, s.auth.Password, nil, nil)
			switch {
			case err != nil:
				return errors.New("GitHub n'a pas répondu")
			case res.StatusCode == http.StatusNoContent:
				return nil
			case res.StatusCode == http.StatusForbidden:
				return errors.New("GitHub n'accorde pas ce droit au jeton")
			}
			return errors.New("refusée par GitHub, qui garde la dernière version d'une image et les images publiques très téléchargées")
		}, nil
	}
	return func(ctx context.Context, digest string) error {
		ses := s.session()
		code, err := ses.delete(ctx, s.base+"/v2/"+repo+"/manifests/"+digest)
		switch {
		case err != nil:
			return errors.New("le registre n'a pas répondu")
		case code < 300:
			return nil
		case code == http.StatusMethodNotAllowed:
			return errors.New("la suppression est désactivée sur ce registre (REGISTRY_STORAGE_DELETE_ENABLED)")
		}
		return fmt.Errorf("refusée par le registre (%d)", code)
	}, nil
}
