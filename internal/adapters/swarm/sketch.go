package swarm

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/LeoMa33/nexora/internal/core"
)

// Sketch est un fichier Compose décrit pour un autre orchestrateur.
type Sketch struct {
	Services []core.Blueprint // un identifiant provisoire, commençant par drawn
	Links    []core.Link
	Names    map[string]string
	Needs    []core.Need
	Refused  []string
	Unread   map[string]string // images que leur registre n'a pas décrites
}

const drawn = "fichier/"

// elsewhere remplace les remarques qui ne valent que pour Swarm.
var elsewhere = map[string]string{
	"privileged":     "Le mode privilégié n'est pas repris. Le service risque de ne pas marcher.",
	"devices":        "Les périphériques du serveur ne sont pas repris. Le service risque de ne pas marcher.",
	"external_links": "« external_links » est ignoré. Reliez les services depuis la carte.",
	"pid":            "Le partage des processus du serveur n'est pas repris.",
	"ipc":            "Le partage de mémoire entre conteneurs n'est pas repris.",
	"links":          "« links » est ignoré : les services d'un même espace se joignent déjà par leur nom.",
}

// Sketch lit un fichier Compose sans rien créer. near dit si les services de
// Docker sont joignables depuis l'autre orchestrateur.
func (r *Reader) Sketch(ctx context.Context, o core.ImportOrder, near bool) (Sketch, error) {
	out := Sketch{Names: map[string]string{}, Links: []core.Link{}, Unread: map[string]string{}}
	p, err := parseStack(ctx, o)
	if err != nil {
		return out, err
	}
	out.Needs, out.Refused = p.needs, []string{}
	for _, x := range p.refused {
		out.Refused = append(out.Refused, strings.ReplaceAll(x, "Swarm", "Kubernetes"))
	}
	contents := map[string][]byte{}
	for kind, list := range map[string][]wantedFile{"secret": p.secrets, "config": p.configs} {
		for _, w := range list {
			if w.content == "" {
				out.Needs = append(out.Needs, w.need)
			}
			contents[kind+"/"+w.name] = []byte(w.content)
		}
	}
	slices.SortStableFunc(out.Needs, func(a, b core.Need) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Key, b.Key)) })
	if len(out.Needs) > 0 {
		return out, nil
	}
	facts := r.facts(ctx, p, o.Auths)
	sources := []core.LinkSource{}
	for _, spec := range p.specs {
		short := strings.TrimPrefix(spec.Name, o.Stack+"_")
		b := r.blueprint(ctx, spec, nil)
		b.ID, b.Name, b.Print = drawn+short, short, ""
		if m := spec.Mode.Replicated; m != nil && m.Replicas != nil {
			b.Replicas = int(*m.Replicas)
			b.Notes = slices.DeleteFunc(b.Notes, func(n string) bool { return strings.HasPrefix(n, "Il est arrêté dans Swarm") })
		}
		for _, n := range p.notes[short] {
			if n = translate(n); n != "" {
				b.Notes = core.AddOnce(b.Notes, n)
			}
		}
		if f, ok := facts[b.Image]; ok && f.Refused == "" {
			b.Exposes = f.Ports
			if h := f.Health; h != nil && spec.TaskTemplate.ContainerSpec.Healthcheck == nil {
				b.Health = &core.Health{Test: h.Test, Interval: cmp.Or(h.Interval, 30*time.Second), Timeout: cmp.Or(h.Timeout, 30*time.Second), StartPeriod: h.StartPeriod, Retries: cmp.Or(h.Retries, 3)}
			}
		} else if ok {
			out.Unread[b.ID] = strings.TrimSuffix(f.Refused, " Vous pouvez écrire la version à la main.")
		}
		for _, port := range p.exposes[short] {
			if !slices.Contains(b.Exposes, port) {
				b.Exposes = append(slices.Clone(b.Exposes), port)
			}
		}
		for i := range b.Mounts {
			// Un dossier du serveur sert tel quel, comme avec Compose.
			b.Mounts[i].Shared = b.Mounts[i].Type == "bind"
		}
		for i := range b.Secrets {
			f := &b.Secrets[i]
			f.ID, f.Data = "secret/"+f.Name, contents["secret/"+f.Name]
		}
		for i := range b.Configs {
			f := &b.Configs[i]
			f.ID, f.Data = "config/"+f.Name, contents["config/"+f.Name]
		}
		src := core.LinkSource{ID: b.ID, Stack: o.Stack, Names: map[string][]string{}, Known: []string{spec.Name, short}, Env: b.Env}
		for _, n := range spec.TaskTemplate.Networks {
			src.Names[n.Target] = append([]string{spec.Name}, n.Aliases...)
		}
		sources = append(sources, src)
		out.Names[b.ID] = short
		out.Services = append(out.Services, b)
	}
	if near {
		if err := r.around(ctx, o.Stack, p, &sources, out.Names); err != nil {
			return out, err
		}
	}
	links, _ := core.InferLinks(sources)
	for _, l := range links {
		if strings.HasPrefix(l.From, drawn) {
			out.Links = append(out.Links, l)
		}
	}
	return out, nil
}

func translate(note string) string {
	for key, text := range elsewhere {
		if note == untranslated[key] {
			return text
		}
	}
	if strings.HasPrefix(note, "Le port ") && strings.Contains(note, "n'était ouvert que sur l'adresse") {
		return "" // aucun port n'est ouvert à Internet, une seule remarque le dit
	}
	return strings.ReplaceAll(note, "Swarm", "Kubernetes")
}

// around ajoute les services de Docker que le fichier peut appeler, par les
// réseaux « external » qu'il cite.
func (r *Reader) around(ctx context.Context, stack string, p parsedStack, sources *[]core.LinkSource, names map[string]string) error {
	outside := []string{}
	for _, n := range p.networks {
		if n.external {
			outside = append(outside, n.name)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	list, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return err
	}
	known := map[string]string{} // identifiant vers nom
	for _, n := range list.Items {
		if slices.Contains(outside, n.Name) {
			known[n.ID] = n.Name
		}
	}
	add := func(list []core.LinkSource, services []core.Service) {
		for _, x := range list {
			y := core.LinkSource{ID: x.ID, Stack: x.Stack, Names: map[string][]string{}, Known: x.Known}
			for id, aliases := range x.Names {
				if name := known[id]; name != "" {
					y.Names[name] = aliases
				}
			}
			if i := slices.IndexFunc(services, func(s core.Service) bool { return s.ID == x.ID }); i >= 0 && len(y.Names) > 0 && x.Stack != stack {
				names[x.ID] = services[i].Name
				*sources = append(*sources, y)
			}
		}
	}
	if c, err := r.Cluster(ctx); err == nil {
		add(c.Directory, c.Services)
	}
	report, err := r.Report(ctx)
	if err == nil {
		add(report.Compose.Directory, report.Compose.Services)
	}
	return nil
}

// facts demande aux registres ce qu'annoncent les images du fichier.
func (r *Reader) facts(ctx context.Context, p parsedStack, auths map[string]*core.RegistryAuth) map[string]core.ImageFacts {
	out := map[string]core.ImageFacts{}
	asked := []core.ImageQuery{}
	for _, s := range p.specs {
		image := s.TaskTemplate.ContainerSpec.Image
		if image == "" || slices.ContainsFunc(asked, func(q core.ImageQuery) bool { return q.Image == image }) {
			continue
		}
		asked = append(asked, core.ImageQuery{Image: image, Auth: auths[image]})
	}
	answers := []core.ImageFacts{}
	if err := r.outside(ctx, "image", 40*time.Second, asked, &answers); err != nil || len(answers) != len(asked) {
		answers = make([]core.ImageFacts, len(asked))
		for i := range answers {
			answers[i].Refused = "Le registre ne répond pas."
		}
	}
	for i, q := range asked {
		a := answers[i]
		if a.Refused != "" {
			// L'image est peut-être déjà sur ce serveur.
			if info := r.image(ctx, q.Image); len(info.ports) > 0 {
				a = core.ImageFacts{Ports: info.ports}
			}
		}
		out[q.Image] = a
	}
	return out
}

func exposed(ports []string) []int {
	out := []int{}
	for _, p := range ports {
		number, protocol, _ := strings.Cut(p, "/")
		if n, err := strconv.Atoi(number); err == nil && n > 0 && (protocol == "" || protocol == "tcp") {
			out = append(out, n)
		}
	}
	return out
}
