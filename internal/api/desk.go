package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/core"
)

// KubeRefIn désigne un objet dans une adresse.
type KubeRefIn struct {
	Group    string `query:"group" maxLength:"253"`
	Version  string `query:"version" maxLength:"63" pattern:"^[a-z0-9]+$" required:"true"`
	Resource string `query:"resource" maxLength:"253" pattern:"^[a-z0-9.-]+$" required:"true"`
	Space    string `query:"space" maxLength:"63" pattern:"^[a-z0-9-]*$"`
}

func (r KubeRefIn) ref(name string) core.KubeRef {
	return core.KubeRef{Group: r.Group, Version: r.Version, Resource: r.Resource, Space: r.Space, Name: name}
}

func (s *Server) deskRoutes(api huma.API) {
	const title, gone = "Kubernetes", "Cet objet n'existe plus dans Kubernetes."
	ask := func(ctx context.Context, a core.DeskAsk) (core.DeskSaid, error) {
		v, err := s.State.AskDesk(ctx, a)
		if err != nil {
			return v, refused(err, gone, title, string(a.Do))
		}
		return v, nil
	}
	// act demande une identité vérifiée et laisse une trace dans le journal.
	act := func(ctx context.Context, what string, a core.DeskAsk) (core.DeskSaid, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return core.DeskSaid{}, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		v, err := ask(ctx, a)
		if err == nil {
			s.Auth.Record(ctx, title, what)
		}
		return v, err
	}
	do := func(ctx context.Context, what string, a core.DeskAsk) (*none, error) {
		if _, err := act(ctx, what, a); err != nil {
			return nil, err
		}
		return &none{}, nil
	}
	named := func(space, name string) core.KubeRef { return core.KubeRef{Space: space, Name: name} }

	huma.Register(api, route("desk", "GET", "/api/desk", "Ce qui n'existe que dans Kubernetes"),
		func(ctx context.Context, _ *none) (*body[*core.KubeDesk], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskSee})
			return &body[*core.KubeDesk]{v.Desk}, err
		})
	huma.Register(api, route("desk-kinds", "GET", "/api/desk/kinds", "Types d'objets du cluster"),
		func(ctx context.Context, _ *none) (*body[[]core.KubeKind], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskKinds})
			return &body[[]core.KubeKind]{v.Kinds}, err
		})
	huma.Register(api, route("desk-list", "GET", "/api/desk/objects", "Objets d'un type"),
		func(ctx context.Context, in *KubeRefIn) (*body[[]core.KubeThing], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskList, Ref: in.ref("")})
			if v.Things == nil {
				v.Things = []core.KubeThing{}
			}
			return &body[[]core.KubeThing]{v.Things}, err
		})
	type oneIn struct {
		KubeRefIn
		Name string `path:"name" maxLength:"253"`
	}
	huma.Register(api, route("desk-read", "GET", "/api/desk/objects/{name}", "Définition d'un objet, sans ses valeurs sensibles"),
		func(ctx context.Context, in *oneIn) (*body[*core.KubePaper], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskRead, Ref: in.ref(in.Name)})
			return &body[*core.KubePaper]{v.Paper}, err
		})
	huma.Register(api, route("desk-drop", "DELETE", "/api/desk/objects/{name}", "Supprimer un objet"),
		func(ctx context.Context, in *oneIn) (*none, error) {
			return do(ctx, in.Resource+" "+in.Name+" supprimé", core.DeskAsk{Do: core.DeskDrop, Ref: in.ref(in.Name)})
		})
	huma.Register(api, route("desk-review", "POST", "/api/desk/review", "Ce qu'une définition changerait"),
		func(ctx context.Context, in *body[core.KubeSheet]) (*body[*core.KubeReview], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskReview, Sheet: in.Body})
			return &body[*core.KubeReview]{v.Review}, err
		})
	huma.Register(api, route("desk-apply", "POST", "/api/desk/apply", "Appliquer une définition après son aperçu"),
		func(ctx context.Context, in *body[core.KubeSheet]) (*none, error) {
			return do(ctx, "Définition appliquée", core.DeskAsk{Do: core.DeskApply, Sheet: in.Body})
		})

	huma.Register(api, route("scaler-save", "PUT", "/api/desk/scalers", "Régler la montée en charge automatique"),
		func(ctx context.Context, in *body[core.ScalerOrder]) (*none, error) {
			return do(ctx, "Montée en charge automatique réglée", core.DeskAsk{Do: core.DeskScale, Scaler: in.Body})
		})
	type serviceIn struct {
		Service string `path:"service" pattern:"^[a-z0-9]{10,64}$"`
	}
	huma.Register(api, route("scaler-drop", "DELETE", "/api/desk/scalers/{service}", "Retirer la montée en charge automatique"),
		func(ctx context.Context, in *serviceIn) (*none, error) {
			return do(ctx, "Montée en charge automatique retirée", core.DeskAsk{Do: core.DeskUnscale, Ref: named("", in.Service)})
		})

	type shelfIn struct {
		Repo    string `query:"repo" maxLength:"500" required:"true"`
		Chart   string `query:"chart" maxLength:"253"`
		Version string `query:"version" maxLength:"100"`
	}
	huma.Register(api, route("chart-shelf", "GET", "/api/desk/shelf", "Applications d'un dépôt Helm, ou réglages de l'une d'elles"),
		func(ctx context.Context, in *shelfIn) (*body[core.ChartShelf], error) {
			v, err := s.State.AskCharts(ctx, core.ChartQuery{Repo: in.Repo, Chart: in.Chart, Version: in.Version})
			if err != nil {
				return nil, refused(err, gone, title, "Dépôt Helm")
			}
			if v.Charts == nil {
				v.Charts = []core.ChartOffer{}
			}
			return &body[core.ChartShelf]{v}, nil
		})
	type nameIn struct {
		Name string `path:"name" maxLength:"253"`
	}
	huma.Register(api, route("chart-values", "GET", "/api/desk/charts/{name}", "Réglages d'une application Helm"),
		func(ctx context.Context, in *nameIn) (*body[*core.KubePaper], error) {
			v, err := ask(ctx, core.DeskAsk{Do: core.DeskChartValues, Ref: named("", in.Name)})
			return &body[*core.KubePaper]{v.Paper}, err
		})
	huma.Register(api, route("chart-save", "PUT", "/api/desk/charts", "Installer ou modifier une application Helm"),
		func(ctx context.Context, in *body[core.ChartOrder]) (*none, error) {
			what := "Application Helm " + in.Body.Name + " installée"
			if in.Body.Update {
				what = "Application Helm " + in.Body.Name + " modifiée"
			}
			return do(ctx, what, core.DeskAsk{Do: core.DeskChart, Chart: in.Body})
		})
	huma.Register(api, route("chart-drop", "DELETE", "/api/desk/charts/{name}", "Désinstaller une application Helm"),
		func(ctx context.Context, in *nameIn) (*none, error) {
			return do(ctx, "Application Helm "+in.Name+" désinstallée", core.DeskAsk{Do: core.DeskChartDrop, Ref: named("", in.Name)})
		})

	type placeIn struct {
		Space string `path:"space" maxLength:"63"`
		Name  string `path:"name" maxLength:"253"`
	}
	huma.Register(api, route("entry-save", "PUT", "/api/desk/entries", "Répondre à un domaine depuis Kubernetes"),
		func(ctx context.Context, in *body[core.EntryOrder]) (*none, error) {
			return do(ctx, "Domaine "+in.Body.Host+" réglé", core.DeskAsk{Do: core.DeskEntry, Entry: in.Body})
		})
	huma.Register(api, route("entry-drop", "DELETE", "/api/desk/entries/{space}/{name}", "Retirer un domaine de Kubernetes"),
		func(ctx context.Context, in *placeIn) (*none, error) {
			return do(ctx, "Domaine "+in.Name+" retiré", core.DeskAsk{Do: core.DeskEntryDrop, Ref: named(in.Space, in.Name)})
		})

	type spaceIn struct {
		Space string `path:"space" pattern:"^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$"`
	}
	huma.Register(api, route("space-add", "POST", "/api/desk/spaces/{space}", "Créer un espace de noms"),
		func(ctx context.Context, in *spaceIn) (*none, error) {
			return do(ctx, "Espace de noms "+in.Space+" créé", core.DeskAsk{Do: core.DeskSpace, Ref: named("", in.Space)})
		})
	huma.Register(api, route("quota-save", "PUT", "/api/desk/quotas", "Plafonner un espace de noms"),
		func(ctx context.Context, in *body[core.KubeQuota]) (*none, error) {
			return do(ctx, "Plafonds de "+in.Body.Space+" réglés", core.DeskAsk{Do: core.DeskQuota, Quota: in.Body})
		})
	huma.Register(api, route("quota-drop", "DELETE", "/api/desk/quotas/{space}", "Retirer les plafonds d'un espace de noms"),
		func(ctx context.Context, in *spaceIn) (*none, error) {
			return do(ctx, "Plafonds de "+in.Space+" retirés", core.DeskAsk{Do: core.DeskQuotaDrop, Ref: named(in.Space, "")})
		})

	huma.Register(api, route("access-add", "POST", "/api/desk/accounts", "Donner un accès limité au cluster"),
		func(ctx context.Context, in *body[core.AccountOrder]) (*body[*core.KubePass], error) {
			v, err := act(ctx, "Accès "+in.Body.Name+" donné", core.DeskAsk{Do: core.DeskAccount, Account: in.Body})
			return &body[*core.KubePass]{v.Pass}, err
		})
	type accountIn struct {
		Name  string `path:"name" maxLength:"63"`
		Space string `query:"space" maxLength:"63"`
	}
	huma.Register(api, route("access-drop", "DELETE", "/api/desk/accounts/{name}", "Couper un accès au cluster"),
		func(ctx context.Context, in *accountIn) (*none, error) {
			return do(ctx, "Accès "+in.Name+" coupé", core.DeskAsk{Do: core.DeskAccountDrop, Ref: named(in.Space, in.Name)})
		})
}
