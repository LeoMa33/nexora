package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/store/db"
)

const keyIgnored = "conseils-ignores"

// Ignored retient les conseils que l'utilisateur a écartés, sous la forme
// « service|conseil ».
type Ignored struct {
	Store *db.Queries
	mu    sync.Mutex
}

func (i *Ignored) all(ctx context.Context) ([]string, error) {
	out := []string{}
	raw, err := i.Store.GetSetting(ctx, keyIgnored)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (i *Ignored) set(ctx context.Context, key string, on bool) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	list, err := i.all(ctx)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(x string) bool { return x == key })
	if on {
		list = append(list, key)
	}
	// Garder les plus récents : un service supprimé laisse les siens.
	raw, err := json.Marshal(list[max(0, len(list)-2000):])
	if err != nil {
		return err
	}
	return i.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyIgnored, Value: raw})
}

func (s *Server) adviceRoutes(api huma.API) {
	type ignoreIn struct {
		Body struct {
			Service string `json:"service" minLength:"1" maxLength:"200"`
			Advice  string `json:"advice" minLength:"1" maxLength:"200"`
			Ignored bool   `json:"ignored"`
		}
	}
	huma.Register(api, route("advice-ignored", "GET", "/api/advice/ignored", "Conseils écartés, sous la forme « service|conseil »"),
		func(ctx context.Context, _ *struct{}) (*body[[]string], error) {
			list, err := s.Ignored.all(ctx)
			if err != nil {
				return nil, refused(err, "", "Lecture des conseils", "")
			}
			return &body[[]string]{list}, nil
		})
	huma.Register(api, route("advice-ignore", "PUT", "/api/advice/ignored", "Écarter un conseil, ou le reprendre"),
		func(ctx context.Context, in *ignoreIn) (*none, error) {
			b := in.Body
			if err := s.Ignored.set(ctx, b.Service+"|"+b.Advice, b.Ignored); err != nil {
				return nil, refused(err, "", "Conseil", b.Service)
			}
			what := "Conseil repris"
			if b.Ignored {
				what = "Conseil écarté"
			}
			s.Auth.Record(context.WithoutCancel(ctx), what, b.Service+", "+b.Advice)
			return &none{}, nil
		})
}
