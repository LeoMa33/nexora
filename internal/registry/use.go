package registry

import (
	"slices"

	"github.com/distribution/reference"

	"github.com/LeoMa33/nexora/internal/core"
)

// place découpe une image en registre, chemin et étiquette.
func place(image string) (host, path, tag string) {
	n, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", "", ""
	}
	if t, ok := n.(reference.Tagged); ok {
		tag = t.Tag()
	} else if _, ok := n.(reference.Digested); !ok {
		tag = "latest"
	}
	return reference.Domain(n), reference.Path(n), tag
}

// Path est le chemin d'une image dans son registre.
func Path(image string) string { _, p, _ := place(image); return p }

// Known liste les images d'un registre que les services utilisent.
func Known(host string, services []core.Service) []string {
	out := []string{}
	for _, s := range services {
		if h, p, _ := place(s.Image); h == host && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// Users liste les services qui utilisent une image, toutes versions comprises.
func Users(host, path string, services []core.Service) []string {
	out := []string{}
	for _, s := range services {
		if h, p, _ := place(s.Image); h == host && p == path {
			out = append(out, s.Name)
		}
	}
	return out
}

// Mark note qui se sert de chaque version, et renvoie ce qu'il faut garder :
// l'image en service, celle que son étiquette donnerait à la prochaine relance
// et celle du retour en arrière de Swarm.
func Mark(host, path string, services []core.Service, list []core.ShelfVersion) (keep []string) {
	keep = []string{}
	mark := func(image, digest, name string, former bool) {
		h, p, tag := place(image)
		if h != host || p != path {
			return
		}
		if n, err := reference.ParseNormalizedNamed(image); err == nil {
			if d, ok := n.(reference.Digested); ok && digest == "" {
				digest = d.Digest().String()
			}
		}
		if former && digest != "" {
			tag = "" // l'étiquette a pu passer à une autre version depuis
		}
		for _, x := range []string{digest, tag} {
			if x != "" && !former {
				keep = append(keep, x)
			}
		}
		for i := range list {
			v := &list[i]
			if (digest == "" || v.Digest != digest && !slices.Contains(v.Parts, digest)) && (tag == "" || !slices.Contains(v.Tags, tag)) {
				continue
			}
			into := &v.Services
			if former {
				into = &v.Former
			}
			if !slices.Contains(*into, name) && !(former && slices.Contains(v.Services, name)) {
				*into = append(*into, name)
			}
		}
	}
	for i := range list {
		list[i].Services, list[i].Former = []string{}, []string{}
	}
	for _, s := range services {
		mark(s.Image, s.Digest, s.Name, false)
		if s.Previous != "" {
			mark(s.Previous, "", s.Name, false)
		}
	}
	for _, s := range services {
		for _, r := range s.Releases {
			mark(r.Image, r.Digest, s.Name, true)
		}
	}
	return keep
}
