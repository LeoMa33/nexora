package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
	"github.com/LeoMa33/nexora/internal/kubelink"
)

var kubeActions = map[core.KubeAction]string{
	core.KubeInstall: "K3s installé", core.KubeAdopt: "K3s du serveur relié",
	core.KubeUpgrade: "K3s mis à jour", core.KubeRemove: "K3s retiré avec ses volumes",
}

type KubeConfig struct {
	Text string `json:"text" minLength:"1" maxLength:"100000"`
}

func (s *Server) kubeRoutes(api huma.API) {
	const title = "Kubernetes"
	sensitive := func(ctx context.Context, what string, run func(context.Context) error) (*none, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		if err := run(ctx); err != nil {
			return nil, refused(err, "", title, what)
		}
		s.Auth.Record(ctx, title, what)
		return &none{}, nil
	}
	huma.Register(api, route("kube", "GET", "/api/kubernetes", "Cluster Kubernetes relié"),
		func(ctx context.Context, _ *none) (*body[kubelink.KubeLink], error) {
			v, err := s.Kube.Status(ctx)
			if err != nil {
				return nil, fail(err)
			}
			return &body[kubelink.KubeLink]{v}, nil
		})
	huma.Register(api, route("kube-site", "GET", "/api/kubernetes/site", "Ce que le serveur permet pour Kubernetes"),
		func(ctx context.Context, _ *none) (*body[core.KubeSite], error) {
			v, err := s.State.KubeSite(ctx)
			if err != nil {
				return nil, refused(err, "", title, "Examen du serveur")
			}
			return &body[core.KubeSite]{v}, nil
		})
	type turnIn struct {
		Action string `path:"action" enum:"install,adopt,upgrade,remove"`
	}
	huma.Register(api, route("kube-turn", "POST", "/api/kubernetes/{action}", "Installer, relier, mettre à jour ou retirer K3s"),
		func(ctx context.Context, in *turnIn) (*none, error) {
			a := core.KubeAction(in.Action)
			return sensitive(ctx, kubeActions[a], func(ctx context.Context) error { return s.Kube.Turn(ctx, a) })
		})
	type portsIn struct{ Body core.KubePorts }
	huma.Register(api, route("kube-ports", "PUT", "/api/kubernetes/ports", "Ports publics que Kubernetes peut prendre"),
		func(ctx context.Context, in *portsIn) (*none, error) {
			return sensitive(ctx, "Ports publics changés", func(ctx context.Context) error { return s.Kube.Open(ctx, in.Body) })
		})
	type passageIn struct{ Body core.PassageOrder }
	huma.Register(api, route("passage-open", "POST", "/api/passages", "Donner à un service Docker un nom dans Kubernetes"),
		func(ctx context.Context, in *passageIn) (*none, error) {
			return sensitive(ctx, "Passage "+in.Body.Name+" ouvert", func(ctx context.Context) error { return s.State.OpenPassage(ctx, in.Body) })
		})
	type passageID struct {
		Space string `path:"space" maxLength:"63"`
		Name  string `path:"name" maxLength:"63"`
	}
	huma.Register(api, route("passage-drop", "DELETE", "/api/passages/{space}/{name}", "Retirer un passage"),
		func(ctx context.Context, in *passageID) (*none, error) {
			id := in.Space + "/" + in.Name
			return sensitive(ctx, "Passage "+id+" retiré", func(ctx context.Context) error { return s.State.DropPassage(ctx, id) })
		})
	type doorIn struct {
		Body struct {
			Service string `json:"service" pattern:"^[a-z0-9]{10,64}$"`
			Port    int    `json:"port" minimum:"1" maximum:"65535"`
		}
	}
	huma.Register(api, route("door-open", "POST", "/api/doors", "Donner une adresse fixe à un service Kubernetes"),
		func(ctx context.Context, in *doorIn) (*none, error) {
			return sensitive(ctx, "Adresse fixe créée", func(ctx context.Context) error {
				_, err := s.State.OpenDoor(ctx, core.DoorOrder{Service: in.Body.Service, Port: in.Body.Port})
				return err
			})
		})
	type linkIn struct{ Body KubeConfig }
	huma.Register(api, route("kube-link", "PUT", "/api/kubernetes", "Relier un cluster par son kubeconfig"),
		func(ctx context.Context, in *linkIn) (*none, error) {
			return sensitive(ctx, "Cluster relié", func(ctx context.Context) error { return s.Kube.Link(ctx, in.Body.Text) })
		})
	huma.Register(api, route("kube-unlink", "DELETE", "/api/kubernetes", "Délier le cluster, qui continue de tourner"),
		func(ctx context.Context, _ *none) (*none, error) {
			return sensitive(ctx, "Cluster délié", s.Kube.Unlink)
		})
}
