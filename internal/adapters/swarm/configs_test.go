package swarm

import (
	"testing"

	"github.com/moby/moby/api/types/swarm"
)

func TestConfigFamilies(t *testing.T) {
	file := func(id, name string, labels map[string]string) swarm.Config {
		return swarm.Config{ID: id, Spec: swarm.ConfigSpec{Annotations: swarm.Annotations{Name: name, Labels: labels}}}
	}
	stack := map[string]string{labelStack: "site"}
	list := configFamilies([]swarm.Config{
		file("c10", "site_nginx.v10", map[string]string{labelStack: "site", labelConfig: "site_nginx", labelVersion: "10"}),
		file("c1", "site_nginx", stack),
		file("c2", "site_nginx.v2", map[string]string{labelStack: "site", labelConfig: "site_nginx", labelVersion: "2"}),
		file("autre", "libre", nil),
	})
	if len(list) != 2 || list[1].base != "site_nginx" || list[1].list[0].ID != "c10" || list[1].list[2].ID != "c1" {
		t.Fatalf("familles : %+v", list)
	}
	reads := func(id, config string) swarm.Service {
		return swarm.Service{ID: id, Spec: swarm.ServiceSpec{TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{
			Configs: []*swarm.ConfigReference{{ConfigID: config}}}}}}
	}
	x := list[1].sealed([]swarm.Service{reads("vieux", "c1"), reads("neuf", "c10"), reads("ailleurs", "autre")})
	if x.ID != "c10" || x.Version != 10 || !x.Reverts || len(x.Outdated) != 1 || x.Outdated[0] != "vieux" {
		t.Errorf("résumé : %+v", x)
	}
	if y := list[0].sealed(nil); y.Version != 1 || y.Reverts {
		t.Errorf("un fichier jamais modifié est en version 1 : %+v", y)
	}
}
