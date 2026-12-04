package appservice

import (
	"context"
	"errors"
	"net/http"
	"time"

	"gitlab.com/kettary/media-search/internal/catalogupdate"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/session"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
)

type setupError string

func (e setupError) Error() string         { return string(e) }
func (e setupError) PublicMessage() string { return string(e) }

type catalogSearch func(context.Context, string, string, []string) ([]model.Item, []string, error)

type withCatalog struct {
	model.Adapter
	catalog       catalogSearch
	authenticated bool
}

func (a withCatalog) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.authenticated {
		return a.findCatalog(ctx, kind, query, readers)
	}
	items, notes, err := a.Adapter.Search(ctx, kind, query, readers)
	if err == nil || ctx.Err() != nil {
		return items, notes, err
	}
	extra, info, catalogErr := a.findCatalog(ctx, kind, query, readers)
	notes = append(notes, search.PublicMessage(err, "Прямой поиск на трекере недоступен."))
	notes = append(notes, info...)
	return append(items, extra...), notes, catalogErr
}

func (a withCatalog) findCatalog(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	items, notes, err := a.catalog(ctx, kind, query, readers)
	for i := range items {
		if items[i].Details == nil {
			items[i].Details = map[string]any{}
		}
		items[i].Details["origin"] = "catalog"
	}
	return items, notes, err
}

// Only a site response explicitly requesting login invalidates a saved session.
type sessionAdapter struct {
	model.Adapter
	sessions interface {
		Generation(string) uint64
		Invalidate(string, uint64) error
	}
	source string
}

func (a sessionAdapter) expired(generation uint64, err error) error {
	var required source.LoginRequired
	if errors.As(err, &required) {
		if e := a.sessions.Invalidate(a.source, generation); e != nil {
			return e
		}
	}
	return err
}
func (a sessionAdapter) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	generation := a.sessions.Generation(a.source)
	items, notes, err := a.Adapter.Search(ctx, kind, query, readers)
	return items, notes, a.expired(generation, err)
}
func (a sessionAdapter) Download(ctx context.Context, id string) ([]byte, error) {
	generation := a.sessions.Generation(a.source)
	b, err := a.Adapter.Download(ctx, id)
	return b, a.expired(generation, err)
}

func adapters(sessions *session.Manager, profile, bundle string) Factory {
	lv, rt := source.NewLibriVox(), source.NewRuTor()

	return func(ctx context.Context, id string) (model.Adapter, error) {
		switch id {
		case "librivox":
			return lv, nil
		case "rutor":
			return rt, nil
		case "kinozal", "rutracker", store.DirectNNM:
			base := &http.Client{Timeout: 9 * time.Second}
			saved, statusErr := sessions.Status(ctx, id)
			client := base
			if statusErr == nil {
				var err error
				client, err = sessions.Client(ctx, id, base)
				if err != nil {
					statusErr = err
					client = base
				}
			}
			wrap := func(site model.Adapter) model.Adapter {
				if saved && statusErr == nil {
					return sessionAdapter{site, sessions, id}
				}
				return site
			}
			switch id {
			case "kinozal":
				site := source.NewKinozal(client)
				return withCatalog{wrap(site), site.SearchCatalog, saved && statusErr == nil}, nil
			case "rutracker":
				catalog := source.NewRuTrackerCatalog(catalogupdate.ActivePath(ctx, profile, bundle))
				return withCatalog{wrap(source.NewRuTracker(client)), catalog.Search, saved && statusErr == nil}, nil
			default:
				if statusErr != nil {
					return nil, setupError("Не удалось открыть сессию. Проверьте вход в настройках источника.")
				}
				return wrap(source.NewNNMClubWithClient(client)), nil
			}
		default:
			return nil, setupError("Источник недоступен.")
		}
	}
}
