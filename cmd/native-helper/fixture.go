package main

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.com/kettary/media-search/internal/appservice"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
)

// Fixtures exercise the production settings, index, search and torrent validation
// without opening the real profile, Keychain, network or browser.
func newFixture() (*appservice.Service, func(), error) {
	dir, err := os.MkdirTemp("", "fonoteka-fixture-")
	if err != nil {
		return nil, nil, err
	}
	prefs, err := store.OpenPreferences(dir)
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	db, err := store.OpenIndex(dir)
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	sessions := &fixtureSessions{saved: make(map[string]bool)}
	fixtures := map[string]*fixtureSource{}
	for _, s := range prefs.Get().Sources {
		fixtures[s.ID] = &fixtureSource{id: s.ID, sessions: sessions}
	}
	factory := func(_ context.Context, id string) (model.Adapter, error) { return fixtures[id], nil }
	service := appservice.New(prefs, search.New(db), factory, sessions)
	return service, func() { db.Close(); os.RemoveAll(dir) }, nil
}

type fixtureSessions struct {
	mu    sync.Mutex
	saved map[string]bool
}

func (s *fixtureSessions) Status(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved[id], ctx.Err()
}
func (s *fixtureSessions) Login(ctx context.Context, id string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(300 * time.Millisecond):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved[id] = true
	return nil
}
func (s *fixtureSessions) Logout(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.saved, id)
	return nil
}

type fixtureSource struct {
	id         string
	sessions   *fixtureSessions
	failedOnce atomic.Bool
}

func (*fixtureSource) Supports(kind string) bool { return kind == "audiobook" }
func (s *fixtureSource) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	row := model.Item{ID: "101", Title: "Детство", Author: "Лев Толстой", Readers: []string{"Иван Иванов"}, Duration: "03:10:00", Torrent: "303"}
	delay := 100 * time.Millisecond
	switch s.id {
	case "librivox":
		row.ID = "detstvo-test"
		row.Authors = []string{row.Author}
		row.Direct = "https://archive.org/compress/fixture/formats=64KBPS%20MP3&file=/detstvo.zip"
		row.Torrent = "https://www.archive.org/download/fixture/detstvo.torrent"
	case "rutor":
		delay = 800 * time.Millisecond
		row.Readers = []string{"Анна Петрова", "Иван Иванов"}
		row.Duration = "02:54:00"
		row.ID, row.Torrent = "102", "102"
		seeds := int64(0)
		observed := float64(time.Now().Add(-40 * time.Minute).Unix())
		row.Seeds, row.Observed = &seeds, &observed
	case "rutracker", "kinozal":
		delay = 500 * time.Millisecond
		row.Readers = []string{"Анна Петрова"}
		row.Torrent = ""
		row.Details = map[string]any{"origin": "catalog", "language_unverified": s.id == "rutracker"}
		if s.id == "rutracker" && strings.EqualFold(strings.TrimSpace(query), "Отрочество") {
			row.ID, row.Title = "104", "Отрочество"
			delete(row.Details, "language_unverified")
		}
	case store.DirectNNM:
		delay = 950 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-time.After(delay):
	}
	if s.id == store.DirectNNM && !s.failedOnce.Swap(true) {
		return nil, nil, errors.New("fixture outage")
	}
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(strings.ToLower(row.Title+" "+row.Author), term) {
			return nil, nil, nil
		}
	}
	size := int64(100 << 20)
	row.Size = &size
	return []model.Item{row}, nil, nil
}

const fixtureTorrent = "d4:infod6:lengthi1e4:name11:fixture.txt12:piece lengthi16384e6:pieces20:01234567890123456789ee"

func (s *fixtureSource) Download(ctx context.Context, token string) ([]byte, error) {
	if (s.id == "kinozal" && token == "101") || (s.id == "rutracker" && token == "104") {
		saved, err := s.sessions.Status(ctx, s.id)
		if err != nil {
			return nil, err
		}
		if !saved {
			return nil, source.LoginRequired("Для получения файла требуется вход на трекере.")
		}
		return []byte(fixtureTorrent), nil
	}
	expected, ok := map[string]string{
		"rutor":         "102",
		"librivox":      "https://www.archive.org/download/fixture/detstvo.torrent",
		store.DirectNNM: "303",
	}[s.id]
	if !ok || token != expected {
		return nil, search.ErrRefresh
	}
	return []byte(fixtureTorrent), ctx.Err()
}

func writeFixtureZIP(w io.Writer) error {
	z := zip.NewWriter(w)
	entry, err := z.Create("Пример.txt")
	if err != nil {
		return err
	}
	if _, err = io.WriteString(entry, "Тестовая загрузка Фонотеки.\n"); err != nil {
		return err
	}
	return z.Close()
}
