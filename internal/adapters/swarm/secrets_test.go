package swarm

import (
	"strings"
	"testing"

	"github.com/moby/moby/api/types/swarm"
)

func secret(id, name string, labels map[string]string) swarm.Secret {
	return swarm.Secret{ID: id, Spec: swarm.SecretSpec{Annotations: swarm.Annotations{Name: name, Labels: labels}}}
}

func reader(id string, secrets ...string) swarm.Service {
	s := swarm.Service{ID: id}
	c := &swarm.ContainerSpec{}
	for _, x := range secrets {
		c.Secrets = append(c.Secrets, &swarm.SecretReference{SecretID: x})
	}
	s.Spec.TaskTemplate.ContainerSpec = c
	return s
}

func TestVersionsFormOneSecret(t *testing.T) {
	list := []swarm.Secret{
		secret("a0", "mdp", nil),
		secret("a1", "mdp.v1", map[string]string{labelSecret: "mdp", labelVersion: "1"}),
		secret("a10", "mdp.v10", map[string]string{labelSecret: "mdp", labelVersion: "10"}),
		secret("b0", "autre", nil),
	}
	got := families(list)
	if len(got) != 2 || got[1].base != "mdp" || got[1].latest.ID != "a10" {
		t.Fatalf("regroupement inattendu : %+v", got)
	}
	s := got[1].sealed([]swarm.Service{reader("vieux", "a0"), reader("ancien", "b0", "a1"), reader("neuf", "a10")})
	if strings.Join(s.Outdated, ",") != "vieux,ancien" || !s.Reverts {
		t.Fatalf("services en retard : %v, retour possible : %v", s.Outdated, s.Reverts)
	}
	if s := got[0].sealed(nil); len(s.Outdated) != 0 || s.Reverts {
		t.Fatalf("un secret jamais modifié est à jour : %+v", s)
	}
}

func TestRecreatedOriginIsUpToDate(t *testing.T) {
	// Un redéploiement de la stack ramène les services sur le secret d'origine,
	// qui a été recréé avec la nouvelle valeur.
	f := families([]swarm.Secret{
		secret("a0", "mdp", nil),
		secret("a1", "mdp.v1", map[string]string{labelSecret: "mdp", labelVersion: "1", labelTwin: "a0"}),
	})[0]
	s := f.sealed([]swarm.Service{reader("redeploye", "a0")})
	if len(s.Outdated) != 0 || s.Reverts || f.latest.ID != "a1" {
		t.Fatalf("le secret recréé porte la dernière valeur : %+v", s)
	}
}

func TestVersionNameFits(t *testing.T) {
	if n := versionName(strings.Repeat("x", 64), 12); len(n) != 64 || !strings.HasSuffix(n, ".v12") {
		t.Fatalf("nom inattendu : %q", n)
	}
}
