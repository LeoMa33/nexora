package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"github.com/LeoMa33/nexora/internal/store/db"
)

const (
	keyLogos = "logos"
	webp     = "data:image/webp;base64,"
	png      = "data:image/png;base64,"
)

// Logos garde les logos choisis, par nom de service : un service recréé
// retrouve le sien. Le navigateur envoie toujours une petite image dessinée par
// lui, jamais le fichier d'origine : un SVG peut contenir du code.
type Logos struct {
	Store *db.Queries
	mu    sync.Mutex
}

type LogoEdit struct {
	Image string `json:"image" maxLength:"60000" pattern:"^data:image/(webp|png);base64,[A-Za-z0-9+/=]+$"`
}

func (l *Logos) all(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	raw, err := l.Store.GetSetting(ctx, keyLogos)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

// set remplace le logo d'un service, ou le retire si image est vide.
func (l *Logos) set(ctx context.Context, name, image string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	list, err := l.all(ctx)
	if err != nil {
		return err
	}
	if image == "" {
		if _, ok := list[name]; !ok {
			return nil
		}
		delete(list, name)
	} else {
		list[name] = image
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return l.Store.SaveSetting(ctx, db.SaveSettingParams{Name: keyLogos, Value: raw})
}

// drawn vérifie que le contenu est bien celui d'une image, pas son seul nom.
func drawn(image string) bool {
	if rest, ok := strings.CutPrefix(image, png); ok {
		b, err := base64.StdEncoding.DecodeString(rest)
		return err == nil && strings.HasPrefix(string(b), "\x89PNG\r\n")
	}
	rest, ok := strings.CutPrefix(image, webp)
	b, err := base64.StdEncoding.DecodeString(rest)
	return ok && err == nil && len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

func (s *Server) logoRoutes(api huma.API) {
	type byName struct {
		Name string `path:"name" pattern:"^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$"`
	}
	type editIn struct {
		Name string `path:"name" pattern:"^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$"`
		Body LogoEdit
	}
	huma.Register(api, route("logos", "GET", "/api/logos", "Logos choisis, par service"),
		func(ctx context.Context, _ *struct{}) (*body[map[string]string], error) {
			list, err := s.Logos.all(ctx)
			if err != nil {
				return nil, refused(err, "", "Lecture des logos", "")
			}
			return &body[map[string]string]{list}, nil
		})
	huma.Register(api, route("logo-set", "PUT", "/api/logos/{name}", "Choisir le logo d'un service"),
		func(ctx context.Context, in *editIn) (*none, error) {
			if !drawn(in.Body.Image) {
				return nil, huma.Error422UnprocessableEntity("Ce fichier n'est pas une image.")
			}
			if err := s.Logos.set(ctx, in.Name, in.Body.Image); err != nil {
				return nil, refused(err, "", "Logo choisi", in.Name)
			}
			return &none{}, nil
		})
	huma.Register(api, route("logo-drop", "DELETE", "/api/logos/{name}", "Remettre le logo d'origine d'un service"),
		func(ctx context.Context, in *byName) (*none, error) {
			if err := s.Logos.set(ctx, in.Name, ""); err != nil {
				return nil, refused(err, "", "Logo retiré", in.Name)
			}
			return &none{}, nil
		})
}
