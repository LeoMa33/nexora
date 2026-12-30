package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// NetworkEdit crée un réseau (Create) ou en modifie un (Network), puis y
// ajoute et en retire des services.
type NetworkEdit struct {
	Network  string        `json:"network,omitempty" pattern:"^[a-z0-9]{0,64}$"`
	Create   string        `json:"create,omitempty" maxLength:"63"`
	Internal bool          `json:"internal,omitempty"`
	Add      []core.Member `json:"add" maxItems:"100"`
	Remove   []string      `json:"remove" maxItems:"100"`
	Overlap  []string      `json:"overlap,omitempty" maxItems:"200"`
	Track    *core.Track   `json:"track,omitempty"`
}

var journal = map[core.ServiceAction]string{
	core.ActionRestart: "Service relancé", core.ActionScale: "Répliques changées", core.ActionStop: "Service arrêté",
	core.ActionStart: "Service démarré", core.ActionRollback: "Retour à la version précédente", core.ActionRemove: "Service supprimé",
}

func (s *Server) manageRoutes(api huma.API) {
	type editIn struct{ Body NetworkEdit }
	type byID struct {
		ID string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
	}
	type runIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body core.ServiceOrder
	}
	huma.Register(api, route("network-edit", "POST", "/api/networks", "Créer ou modifier un réseau"),
		func(ctx context.Context, in *editIn) (*body[core.NetworkChange], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			b := in.Body
			if (b.Create == "") == (b.Network == "") || len(b.Add)+len(b.Remove) == 0 {
				return nil, huma.Error422UnprocessableEntity("Choisissez un réseau et au moins un service.")
			}
			name, action := b.Create, "Réseau créé"
			if b.Create == "" {
				name, action = s.networkName(b.Network), "Réseau modifié"
			}
			order := core.NetworkOrder{Network: b.Network, Create: b.Create, Internal: b.Internal, Add: b.Add, Remove: b.Remove, Overlap: b.Overlap}
			if b.Track != nil {
				order.Track = *b.Track
			}
			change, err := s.State.ChangeNetwork(ctx, order)
			if err != nil {
				return nil, refused(err, "Ce réseau ou un de ces services n'existe plus.", action, name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, fmt.Sprintf("%s, services modifiés : %d", name, len(change.Done)))
			return &body[core.NetworkChange]{change}, nil
		})
	huma.Register(api, route("work-dismiss", "DELETE", "/api/works/{id}", "Fermer l'avis d'un changement terminé"),
		func(_ context.Context, in *struct {
			ID string `path:"id" pattern:"^[a-zA-Z0-9-]{8,64}$"`
		}) (*none, error) {
			s.State.Dismiss(in.ID)
			return &none{}, nil
		})
	huma.Register(api, route("network-delete", "DELETE", "/api/networks/{id}", "Supprimer un réseau inutilisé"),
		func(ctx context.Context, in *byID) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			name := s.networkName(in.ID)
			if err := s.State.DeleteNetwork(ctx, in.ID); err != nil {
				return nil, refused(err, "Ce réseau n'existe plus.", "Réseau supprimé", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Réseau supprimé", name)
			return &none{}, nil
		})
	type volumeIn struct{ Body core.VolumeOrder }
	huma.Register(api, route("volume-create", "POST", "/api/volumes", "Créer un volume vide"),
		func(ctx context.Context, in *volumeIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.State.CreateVolume(ctx, in.Body); err != nil {
				return nil, refused(err, "Ce serveur n'existe plus.", "Volume créé", in.Body.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Volume créé", in.Body.Name)
			return &none{}, nil
		})
	type dropIn struct {
		Name string `query:"name" required:"true" maxLength:"320"`
		Node string `query:"node" maxLength:"64"`
	}
	huma.Register(api, route("volume-delete", "DELETE", "/api/volumes", "Supprimer un volume inutilisé et ses données"),
		func(ctx context.Context, in *dropIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.State.DropVolume(ctx, in.Node, in.Name); err != nil {
				return nil, refused(err, "Ce volume n'existe plus.", "Volume supprimé", in.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Volume supprimé", in.Name)
			return &none{}, nil
		})
	huma.Register(api, route("service-run", "POST", "/api/services/{id}/run", "Agir sur un service"),
		func(ctx context.Context, in *runIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			name, action := s.serviceName(in.ID), journal[in.Body.Action]
			if err := s.State.RunService(ctx, in.ID, in.Body); err != nil {
				return nil, refused(err, "Ce service n'existe plus.", action, name)
			}
			detail := name
			if in.Body.Action == core.ActionScale {
				detail = fmt.Sprintf("%s, %d répliques", name, in.Body.Replicas)
			}
			if in.Body.Purge {
				_ = s.Logos.set(context.WithoutCancel(ctx), name, "")
				detail += ", avec sa configuration"
			}
			if n := len(in.Body.Volumes); n > 0 {
				detail += fmt.Sprintf(", volumes supprimés : %d", n)
			}
			s.Auth.Record(context.WithoutCancel(ctx), action, detail)
			return &none{}, nil
		})
}

func (s *Server) keepRoutes(api huma.API) {
	type restoreIn struct {
		ID   string `path:"id" pattern:"^[a-z0-9]{10,64}$"`
		Body core.RestoreOrder
	}
	type byName struct {
		Name string `path:"name" pattern:"^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$"`
	}
	huma.Register(api, route("service-restore", "POST", "/api/services/{id}/restore", "Remettre les réglages de Nexora sur un service"),
		func(ctx context.Context, in *restoreIn) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			name := s.serviceName(in.ID)
			if err := s.State.Restore(ctx, in.ID, in.Body); err != nil {
				return nil, refused(err, goneService, "Réglages remis", name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Réglages remis", fmt.Sprintf("%s, %d réglages", name, len(in.Body.Keys)))
			return &none{}, nil
		})
	huma.Register(api, route("absent-recreate", "POST", "/api/absent/{name}", "Recréer un service disparu"),
		func(ctx context.Context, in *byName) (*body[core.Created], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			image := ""
			for _, a := range s.State.View().Absent {
				if a.Name == in.Name {
					image = a.Image
				}
			}
			if image == "" {
				return nil, refused(core.ErrNotFound, "Nexora n'a plus les réglages de ce service.", "Service recréé", in.Name)
			}
			auth, err := s.Registries.For(ctx, image)
			if err != nil {
				return nil, refused(err, "", "Service recréé", in.Name)
			}
			made, err := s.State.Recreate(ctx, in.Name, auth)
			if err != nil {
				return nil, refused(err, "Nexora n'a plus les réglages de ce service.", "Service recréé", in.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Service recréé", in.Name)
			return &body[core.Created]{made}, nil
		})
	huma.Register(api, route("absent-forget", "DELETE", "/api/absent/{name}", "Oublier un service disparu"),
		func(ctx context.Context, in *byName) (*none, error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			if err := s.State.Forget(ctx, in.Name); err != nil {
				return nil, refused(err, "Nexora n'a plus les réglages de ce service.", "Service oublié", in.Name)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Service oublié", in.Name)
			return &none{}, nil
		})
	huma.Register(api, route("stack-file", "GET", "/api/stacks/{name}/file", "Fichier à jour d'une stack, sans ses valeurs sensibles"),
		func(ctx context.Context, in *byName) (*body[core.StackFile], error) {
			f, err := s.State.StackFile(ctx, in.Name)
			if err != nil {
				return nil, refused(err, "Cette stack n'existe plus.", "Lecture d'une stack", in.Name)
			}
			return &body[core.StackFile]{f}, nil
		})
}

// ImportFile est un fichier Compose et ce qu'il faut pour le comprendre.
type ImportFile struct {
	Orchestrator core.Kind         `json:"orchestrator" enum:"swarm,kubernetes"`
	Stack        string            `json:"stack" minLength:"1" maxLength:"63"`
	Text         string            `json:"text" minLength:"1" maxLength:"1000000"`
	Env          string            `json:"env" maxLength:"200000"`
	Folder       string            `json:"folder" maxLength:"400"`
	Values       map[string]string `json:"values"`
	Print        string            `json:"print,omitempty" maxLength:"64"`
}

func (s *Server) importRoutes(api huma.API) {
	type importIn struct{ Body ImportFile }
	orderOf := func(f ImportFile) core.ImportOrder {
		return core.ImportOrder{Orchestrator: f.Orchestrator, Stack: f.Stack, Text: f.Text, Env: f.Env, Folder: f.Folder, Values: f.Values, Print: f.Print}
	}
	// planOf demande l'aperçu, et retient les accès aux registres privés du fichier.
	planOf := func(ctx context.Context, o *core.ImportOrder) (core.ImportPlan, error) {
		o.Auths = nil
		plan, err := s.State.PlanImport(ctx, *o)
		if err != nil {
			return plan, err
		}
		auths := map[string]*core.RegistryAuth{}
		for _, x := range plan.Services {
			auth, err := s.Registries.For(ctx, x.Draft.Image)
			if err != nil {
				return plan, err
			}
			if auth != nil {
				auths[x.Draft.Image] = auth
			}
		}
		if o.Auths = auths; o.Orchestrator != core.KindKubernetes || len(auths) == 0 {
			return plan, nil
		}
		return s.State.PlanImport(ctx, *o) // les ports d'une image privée se lisent avec son accès
	}
	big := func(op huma.Operation) huma.Operation { op.MaxBodyBytes = maxSecretBody; return op }
	huma.Register(api, big(route("import-plan", "POST", "/api/import/plan", "Aperçu de l'import d'un fichier Compose, sans rien modifier")),
		func(ctx context.Context, in *importIn) (*body[core.ImportPlan], error) {
			o := orderOf(in.Body)
			o.Print = ""
			plan, err := planOf(ctx, &o)
			if err != nil {
				return nil, refused(err, "", "Aperçu d'un import", o.Stack)
			}
			return &body[core.ImportPlan]{plan}, nil
		})
	huma.Register(api, big(route("import", "POST", "/api/import", "Déployer un fichier Compose dont l'aperçu a été confirmé")),
		func(ctx context.Context, in *importIn) (*body[core.ImportResult], error) {
			if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
				return nil, fail(err)
			}
			o := orderOf(in.Body)
			if o.Print == "" {
				return nil, huma.Error422UnprocessableEntity("Demandez d'abord un aperçu.")
			}
			if _, err := planOf(ctx, &o); err != nil {
				return nil, refused(err, "", "Stack importée", o.Stack)
			}
			done, err := s.State.Import(ctx, o)
			if err != nil {
				return nil, refused(err, "", "Stack importée", o.Stack)
			}
			s.Auth.Record(context.WithoutCancel(ctx), "Stack importée", fmt.Sprintf("%s, services déployés : %d, en échec : %d", o.Stack, len(done.Done), len(done.Failed)))
			return &body[core.ImportResult]{done}, nil
		})
}

func (s *Server) serviceName(id string) string {
	for _, x := range s.State.View().Services {
		if x.ID == id {
			return x.Name
		}
	}
	return id
}

func (s *Server) networkName(id string) string {
	for _, n := range s.State.View().Networks {
		if n.ID == id {
			return n.Name
		}
	}
	return id
}
