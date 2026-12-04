package appservice

import (
	"context"
	"errors"
	"testing"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
)

type testSessions struct {
	Sessions
	active      bool
	invalidated string
}

func (s *testSessions) Status(context.Context, string) (bool, error) { return s.active, nil }
func (*testSessions) Generation(string) uint64                       { return 7 }
func (s *testSessions) Invalidate(id string, gen uint64) error {
	if gen != 7 {
		return errors.New("wrong generation")
	}
	s.invalidated, s.active = id, false
	return nil
}

type catalogFile struct {
	model.Adapter
	topic string
	data  []byte
	err   error
}

func (a *catalogFile) Download(_ context.Context, id string) ([]byte, error) {
	a.topic = id
	return a.data, a.err
}

func TestCatalogFileWithLogin(t *testing.T) {
	for _, tracker := range []string{"rutracker", "kinozal"} {
		t.Run(tracker, func(t *testing.T) {
			prefs, err := store.OpenPreferences(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sessions := new(testSessions)
			file := &catalogFile{data: []byte("d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:01234567890123456789ee")}
			service := New(prefs, nil, func(_ context.Context, id string) (model.Adapter, error) {
				if id != tracker {
					t.Fatalf("unexpected tracker %s", id)
				}
				return sessionAdapter{file, sessions, tracker}, nil
			}, sessions)
			var login source.LoginRequired
			ctx := t.Context()
			if _, err := service.CatalogTorrent(ctx, tracker, "341"); !errors.As(err, &login) || file.topic != "" {
				t.Fatalf("guest access = %v, request %s", err, file.topic)
			}
			sessions.active = true
			b, err := service.CatalogTorrent(ctx, tracker, "341")
			if err != nil || len(b) == 0 || file.topic != "341" {
				t.Fatalf("first save = %v, topic %s", err, file.topic)
			}

			file.err = errors.New("temporary failure")
			if _, err := service.CatalogTorrent(ctx, tracker, "341"); err == nil || !sessions.active {
				t.Fatalf("ordinary failure removed account: %v", err)
			}
			file.err = source.LoginRequired("Требуется вход.")
			if _, err := service.CatalogTorrent(ctx, tracker, "341"); !errors.As(err, &login) || sessions.active || sessions.invalidated != tracker {
				t.Fatalf("expired session persisted: %v", err)
			}
			file.topic, file.data, file.err, sessions.active = "", []byte("<html>wrong response</html>"), nil, true
			if b, err := service.CatalogTorrent(ctx, tracker, "341"); err == nil || len(b) != 0 || !sessions.active {
				t.Fatalf("invalid torrent after re-login: %v", err)
			}
			file.topic = ""
			for _, bad := range []struct{ source, item string }{{tracker, "341&other"}, {"nnmclub", "341"}} {
				if _, err := service.CatalogTorrent(ctx, bad.source, bad.item); !errors.Is(err, search.ErrRefresh) || file.topic != "" {
					t.Fatalf("opened invalid file %v, %v", bad, err)
				}
			}
		})
	}
}
