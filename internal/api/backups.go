package api

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/backup"
)

type BackupStart struct {
	// Volumes vide : tous ceux de la nuit.
	Volumes []backup.Target `json:"volumes" maxItems:"500"`
}

type BackupRestore struct {
	Volume   backup.Target `json:"volume"`
	Snapshot string        `json:"snapshot" pattern:"^[0-9a-f]{64}$"`
}

type BackupDrop struct {
	Volume    backup.Target `json:"volume"`
	Snapshots []string      `json:"snapshots" minItems:"1" maxItems:"1000"`
}

type BackupKey struct {
	Key string `json:"key" minLength:"1" maxLength:"500"`
}

func (s *Server) backupRoutes(api huma.API) {
	type planIn struct{ Body backup.Plan }
	type startIn struct{ Body BackupStart }
	type restoreIn struct{ Body BackupRestore }
	type dropIn struct{ Body BackupDrop }
	type keyIn struct{ Body BackupKey }
	const gone = "Ce volume n'existe plus."
	// act contrôle l'identité, agit, puis inscrit l'action au journal.
	act := func(ctx context.Context, action, target string, run func(context.Context) error) (*none, error) {
		if err := s.Auth.Authorize(sessionOf(ctx)); err != nil {
			return nil, fail(err)
		}
		ctx = context.WithoutCancel(ctx)
		if err := run(ctx); err != nil {
			return nil, refused(err, gone, action, target)
		}
		s.Auth.Record(ctx, action, target)
		return &none{}, nil
	}
	huma.Register(api, route("backups", "GET", "/api/backups", "État des sauvegardes"),
		func(ctx context.Context, _ *struct{}) (*body[backup.Report], error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			r, err := s.Backups.Report(ctx)
			if err != nil {
				return nil, refused(err, gone, "Lecture des sauvegardes", "")
			}
			return &body[backup.Report]{r}, nil
		})
	huma.Register(api, route("backup-plan", "PUT", "/api/backups/plan", "Régler la sauvegarde de nuit"),
		func(ctx context.Context, in *planIn) (*none, error) {
			target := "désactivée"
			if in.Body.Nightly {
				target = "activée"
			}
			return act(ctx, "Sauvegarde de nuit réglée", target, func(ctx context.Context) error { return s.Backups.SetPlan(ctx, in.Body) })
		})
	huma.Register(api, route("backup-start", "POST", "/api/backups", "Sauvegarder maintenant"),
		func(ctx context.Context, in *startIn) (*none, error) {
			return act(ctx, "Sauvegarde lancée", "", func(ctx context.Context) error { return s.Backups.Backup(ctx, in.Body.Volumes, false) })
		})
	huma.Register(api, route("backup-restore", "POST", "/api/backups/restore", "Restaurer un volume"),
		func(ctx context.Context, in *restoreIn) (*none, error) {
			return act(ctx, "Restauration lancée", in.Body.Volume.Name, func(ctx context.Context) error {
				return s.Backups.Restore(ctx, in.Body.Volume, in.Body.Snapshot)
			})
		})
	huma.Register(api, route("backup-drop", "POST", "/api/backups/drop", "Supprimer des sauvegardes"),
		func(ctx context.Context, in *dropIn) (*none, error) {
			return act(ctx, "Suppression de sauvegardes lancée", in.Body.Volume.Name, func(ctx context.Context) error {
				return s.Backups.Drop(ctx, in.Body.Volume, in.Body.Snapshots)
			})
		})
	huma.Register(api, route("backup-key", "POST", "/api/backups/key", "Afficher la clé des sauvegardes"),
		func(ctx context.Context, _ *struct{}) (*body[BackupKey], error) {
			var key string
			_, err := act(ctx, "Clé des sauvegardes affichée", "", func(ctx context.Context) (err error) {
				key, err = s.Backups.Key(ctx, true)
				return err
			})
			if err != nil {
				return nil, err
			}
			return &body[BackupKey]{BackupKey{key}}, nil
		})
	huma.Register(api, route("backup-adopt", "PUT", "/api/backups/key", "Reprendre la clé d'une autre installation"),
		func(ctx context.Context, in *keyIn) (*none, error) {
			return act(ctx, "Clé des sauvegardes reprise", "", func(ctx context.Context) error { return s.Backups.AdoptKey(ctx, in.Body.Key) })
		})
}
