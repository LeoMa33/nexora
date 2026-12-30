package core

import (
	"context"
	"regexp"
	"time"
)

// VolumeName est ce que Docker accepte comme nom de volume.
var VolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

// Snapshot est la copie d'un volume à un instant donné.
type Snapshot struct {
	ID     string    `json:"id"`
	Volume string    `json:"volume"`
	At     time.Time `json:"at"`
	Size   int64     `json:"size"`
	// Before est vrai pour une copie faite juste avant une restauration.
	Before bool `json:"before"`
}

// Vault est ce que contient le dossier de sauvegarde d'un serveur.
type Vault struct {
	Snapshots []Snapshot `json:"snapshots"`
	Size      int64      `json:"size"` // place prise sur le disque
}

// VaultOrder lance une sauvegarde. Password ouvre les copies : il arrive avec
// chaque demande et l'agent ne l'écrit nulle part.
type VaultOrder struct {
	Password string   `json:"password"`
	Volumes  []string `json:"volumes"`
	Keep     int      `json:"keep"`   // nombre de jours gardés, 0 pour tout garder
	Verify   bool     `json:"verify"` // relire une partie des copies
	Drop     []string `json:"drop"`   // copies à supprimer
}

type RestoreVolume struct {
	Password string `json:"password"`
	Volume   string `json:"volume"`
	Snapshot string `json:"snapshot"`
}

type VaultFault struct {
	Volume string `json:"volume"` // vide si le problème touche toutes les copies
	Reason string `json:"reason"`
}

// VaultStatus suit la tâche en cours ou la dernière terminée sur un serveur.
type VaultStatus struct {
	Job     int64        `json:"job"` // 0 si l'agent n'a encore rien fait
	Busy    bool         `json:"busy"`
	Volume  string       `json:"volume"`
	Step    string       `json:"step"`
	Percent int          `json:"percent"`
	Done    []string     `json:"done"`
	Failed  []VaultFault `json:"failed"`
	Notes   []VaultFault `json:"notes"`
	// Broken est vrai si une restauration a échoué en laissant le volume abîmé.
	Broken bool `json:"broken"`
}

// VaultKeeper copie et restaure les volumes du serveur où il tourne. Backup et
// RestoreVolume rendent la main aussitôt : VaultStatus dit où elles en sont.
type VaultKeeper interface {
	Vault(ctx context.Context, password string) (Vault, error)
	Backup(ctx context.Context, o VaultOrder) (int64, error)
	RestoreVolume(ctx context.Context, o RestoreVolume) (int64, error)
	VaultStatus(ctx context.Context) (VaultStatus, error)
}

var snapshotID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (o VaultOrder) Check() error {
	for _, v := range o.Volumes {
		if !VolumeName.MatchString(v) || Reserved(v) {
			return Refusal("Ce volume ne peut pas être sauvegardé ici.")
		}
	}
	for _, id := range o.Drop {
		if !snapshotID.MatchString(id) {
			return Refusal("Cette sauvegarde n'existe plus.")
		}
	}
	return nil
}

func (o RestoreVolume) Check() error {
	if !VolumeName.MatchString(o.Volume) || Reserved(o.Volume) {
		return Refusal("Ce volume ne peut pas être restauré ici.")
	}
	if !snapshotID.MatchString(o.Snapshot) {
		return Refusal("Cette sauvegarde n'existe plus.")
	}
	return nil
}
