package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kettarry/phonoteka/internal/appservice"
	"github.com/kettarry/phonoteka/internal/model"
	"github.com/kettarry/phonoteka/internal/store"

	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/torrent"
)

type shelfIPC struct {
	commands *io.PipeWriter
	events   *io.PipeReader
	out      *json.Decoder
	exited   chan error
}

func startShelfIPC(t *testing.T, profile string) *shelfIPC {
	t.Helper()
	service, cleanup, err := newFixture()
	if err != nil {
		t.Fatal(err)
	}
	return startShelfIPCWithService(t, profile, service, cleanup)
}

func startShelfIPCWithService(t *testing.T, profile string, service *appservice.Service, cleanup func()) *shelfIPC {
	t.Helper()
	input, commands := io.Pipe()
	events, output := io.Pipe()
	client := &shelfIPC{commands, events, json.NewDecoder(events), make(chan error, 1)}
	go func() {
		err := serve(input, output, service, true, profile)
		output.Close()
		cleanup()
		client.exited <- err
	}()
	var e event
	if err := client.out.Decode(&e); err != nil || e.Type != "ready" {
		t.Fatal(e, err)
	}
	t.Cleanup(func() { client.stop(t) })
	return client
}

func (c *shelfIPC) stop(t *testing.T) {
	t.Helper()
	if c.commands == nil {
		return
	}
	c.commands.Close()
	io.Copy(io.Discard, c.events)
	c.events.Close()
	c.commands = nil
	if err := <-c.exited; err != nil {
		t.Error(err)
	}
}

func (c *shelfIPC) run(t *testing.T, r request) ([]recording, event) {
	t.Helper()
	r.V, r.ID = 1, r.Op
	if err := json.NewEncoder(c.commands).Encode(r); err != nil {
		t.Fatal(err)
	}
	var books []recording
	for {
		var e event
		if err := c.out.Decode(&e); err != nil {
			t.Fatal(err)
		}
		if e.ID != r.ID {
			t.Fatalf("unexpected operation id %q", e.ID)
		}
		if e.Items != nil {
			books = append(books, (*e.Items)...)
		}
		if e.Type == "error" || e.Type == "done" {
			return books, e
		}
	}
}

func TestFavoritesAcrossHelperRestarts(t *testing.T) {
	profile, output := t.TempDir(), t.TempDir()
	c := startShelfIPC(t, profile)
	saved := make(map[string]recording)
	for _, id := range []string{"librivox", "kinozal", "rutor", "rutracker", "nnmclub"} {
		r := request{Op: "search", Source: id, Query: "Детство"}
		found, _ := c.run(t, r)
		if id == "nnmclub" && len(found) == 0 { // The fixture fails its first request.
			found, _ = c.run(t, r)
		}
		if len(found) != 1 {
			t.Fatalf("%s returned %d results", id, len(found))
		}
		add := request{Op: "shelfAdd", Item: found[0].ID}
		books, e := c.run(t, add)
		if e.Type != "done" || len(books) != 1 {
			t.Fatal(books, e)
		}
		book := books[0]
		if book.ID != found[0].ID || book.Source != id || book.Title != found[0].Title || book.Author != found[0].Author ||
			!reflect.DeepEqual(book.Authors, found[0].Authors) || !reflect.DeepEqual(book.Readers, found[0].Readers) || book.Page != found[0].Page || book.AddedAt == 0 {
			t.Fatalf("incomplete saved recording %+v", book)
		}
		dup, e := c.run(t, add)
		if e.Type != "done" || len(dup) != 1 || dup[0].AddedAt != book.AddedAt {
			t.Fatal("duplicate did not preserve the bookmark date", dup, e)
		}
		saved[id] = book
	}
	c.stop(t)
	c = startShelfIPC(t, profile) // New actions, fixtures, index and service. Only favorites.sqlite survives.
	books, e := c.run(t, request{Op: "shelfList"})
	if e.Type != "done" || len(books) != len(saved) {
		t.Fatal(books, e)
	}
	for i, book := range books {
		if !reflect.DeepEqual(saved[book.Source], book) || i > 0 && books[i-1].AddedAt < book.AddedAt {
			t.Fatalf("snapshot or order changed: %+v", book)
		}
		if book.Candidate {
			if book.Filename != "" || book.Page == "" {
				t.Fatal("unconfirmed language gained a download action")
			}
			continue
		}
		r := request{Op: "save", Action: "shelf", Item: book.ID, Kind: "torrent", Path: filepath.Join(output, book.Source+".torrent")}
		if book.RequiresLogin {
			if _, e := c.run(t, r); e.Code != "login_required" || e.Source != book.Source {
				t.Fatal("missing authentication prompt", e)
			}
			c.run(t, request{Op: "session", Action: "login", Source: book.Source})
		}
		if _, e := c.run(t, r); e.Type != "done" {
			t.Fatal(book.Source, e)
		}
		data, err := os.ReadFile(r.Path)
		if err != nil || torrent.Validate(data) != nil {
			t.Fatal("invalid torrent from favorite", err)
		}
		if book.Source == "librivox" {
			if len(book.Authors) != 1 || book.Authors[0] != book.Author {
				t.Fatal("missing structured author")
			}
			r.Kind, r.Path = "audio", filepath.Join(output, "book.zip")
			if _, e := c.run(t, r); e.Type != "done" {
				t.Fatal(e)
			}
			z, err := zip.OpenReader(r.Path)
			if err != nil {
				t.Fatal(err)
			}
			z.Close()
		}
	}
	r := request{Op: "shelfRemove", Item: saved["rutor"].ID}
	for range 2 {
		if _, e := c.run(t, r); e.Type != "done" {
			t.Fatal(e)
		}
	}
	c.stop(t)
	c = startShelfIPC(t, profile)
	books, _ = c.run(t, request{Op: "shelfList"})
	if len(books) != 4 {
		t.Fatal("removed bookmark returned after restart")
	}
	if _, e := c.run(t, request{Op: "shelfAdd", Item: r.Item}); e.Type != "error" {
		t.Fatal("accepted an unseen recording")
	}
}

func TestFavoritesDoNotPersistPrivateDownloadReferences(t *testing.T) {
	for _, id := range []string{"librivox", "nnmclub", "kinozal", "rutor", "rutracker"} {
		item := search.Recording{SourceItemID: "123", Direct: "https://archive.org/download/id/book.zip?auth=private",
			Download: "search-session-handle", TorrentToken: "https://bulk.nnmclub.to/download.php?csid=private"}
		row := recording{ID: "result", Title: "Title", Filename: "Title.zip"}
		f := newFavorite(id, item, row)
		b, err := json.Marshal(f)
		if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "search-session-handle") {
			t.Fatal("unsafe references stored", id)
		}
		if (id == "librivox" || id == "nnmclub") && (f.Book.Filename != "" || f.Torrent != "" || f.Audio != "") {
			t.Fatal("offered an unrestorable download", id)
		}
	}
}

func TestUnreadableFavoritesIsAnError(t *testing.T) {
	profile := t.TempDir()
	broken := []byte("damaged file")
	file := filepath.Join(profile, "favorites.sqlite")
	if err := os.WriteFile(file, broken, 0600); err != nil {
		t.Fatal(err)
	}
	db := &favoritesDB{profile: profile}
	defer db.close()
	err := db.each(context.Background(), func(recording) { t.Fatal("unexpected record") })
	if !errors.Is(err, errFavorites) || db.remove(t.Context(), "unknown") == nil {
		t.Fatal("corrupt favorites were treated as empty")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != string(broken) {
		t.Fatal("corrupt file overwritten")
	}
}

func TestFavoritesRetryAfterProfileRecovery(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile")
	if err := os.WriteFile(profile, []byte("unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	db := &favoritesDB{profile: profile}
	defer db.close()
	if _, err := db.get(t.Context(), "id"); !errors.Is(err, errFavorites) {
		t.Fatalf("unavailable profile: %v", err)
	}
	if err := os.Rename(profile, profile+".old"); err != nil {
		t.Fatal(err)
	}
	book := recording{ID: "id", Title: "Книга", Source: "librivox"}
	saved, err := db.add(t.Context(), book.ID, &favorite{Book: book})
	if err != nil || saved.AddedAt == 0 {
		t.Fatal(saved, err)
	}
	if got, err := db.get(t.Context(), book.ID); err != nil || got.Book.Title != book.Title {
		t.Fatal(got, err)
	}
}

func TestFavoritesFrameLimit(t *testing.T) {
	db := &favoritesDB{}
	defer db.close()
	huge := recording{ID: "id", Title: strings.Repeat("<", maxFavoriteBody/6+1)}
	if _, err := db.add(t.Context(), huge.ID, &favorite{Book: huge}); err == nil {
		t.Fatal("oversized bookmark accepted")
	}
	if _, err := db.get(t.Context(), huge.ID); !errors.Is(err, errNotFound) {
		t.Fatal(err)
	}
}

func TestDownloadFavoriteFromOfflineIndexAfterRestart(t *testing.T) {
	profile, indexDir := t.TempDir(), t.TempDir()
	idx, err := store.OpenIndex(indexDir)
	if err != nil {
		t.Fatal(err)
	}
	pref, err := store.OpenPreferences(indexDir)
	if err != nil {
		t.Fatal(err)
	}
	service := appservice.New(pref, search.New(idx), func(context.Context, string) (model.Adapter, error) {
		return nil, errors.New("source offline")
	}, nil)
	const title = "Детство"
	const cover = "https://archive.org/download/test/art.jpg"
	for source, ids := range map[string][]string{"librivox": {"detstvo-test", "another-release"}, store.DirectNNM: {"101"}} {
		var cached []model.Item
		for _, id := range ids {
			item := model.Item{ID: id, Title: title, HasTorrent: true}
			switch id {
			case "detstvo-test":
				item.CoverURL = cover
			case "another-release":
				item.CoverURL = cover + "?token=private"
			}
			cached = append(cached, item)
		}
		if err := idx.Save(t.Context(), source, "audiobook", cached, time.Now().Add(-80*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	c := startShelfIPCWithService(t, profile, service, func() { idx.Close() })
	var saved []recording
	for _, source := range []string{"librivox", store.DirectNNM} {
		rows, e := c.run(t, request{Op: "search", Source: source, Query: title})
		if len(rows) == 0 || e.Type != "done" {
			t.Fatal(source, rows, e)
		}
		for _, row := range rows {
			books, e := c.run(t, request{Op: "shelfAdd", Item: row.ID})
			if len(books) != 1 || e.Type != "done" || books[0].Filename == "" || books[0].Origin != "index" {
				t.Fatal(source, books, e)
			}
			wantCover := ""
			if row.Page == "https://librivox.org/detstvo-test/" {
				wantCover = cover
			}
			if row.CoverURL != wantCover || books[0].CoverURL != wantCover {
				t.Fatal(row, books[0])
			}
			saved = append(saved, books[0])
		}
	}
	if len(saved) != 3 {
		t.Fatalf("saved %d cached recordings", len(saved))
	}
	c.stop(t)
	// This process starts with a new search index and fresh download handles.
	c = startShelfIPC(t, profile)
	restored, done := c.run(t, request{Op: "shelfList"})
	if done.Type != "done" || len(restored) != len(saved) {
		t.Fatal(restored, done)
	}
	for _, book := range restored {
		if book.Page == "https://librivox.org/detstvo-test/" && book.CoverURL != cover {
			t.Fatal(book)
		}
		path := filepath.Join(t.TempDir(), "book.torrent")
		r := request{Op: "save", Action: "shelf", Kind: "torrent", Item: book.ID, Path: path}
		if book.Source == store.DirectNNM {
			if _, e := c.run(t, r); e.Type != "error" {
				t.Fatal("failed source unexpectedly downloaded", e)
			}
		}
		_, e := c.run(t, r)
		if strings.Contains(book.Page, "another-release") {
			if e.Type != "error" {
				t.Fatal("saved another release with the same title", e)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("created a file after failure", err)
			}
			continue
		}
		if e.Type != "done" {
			t.Fatal(book, e)
		}
		bytes, err := os.ReadFile(path)
		if err != nil || torrent.Validate(bytes) != nil {
			t.Fatal("invalid torrent from indexed favorite", err)
		}
	}
}
