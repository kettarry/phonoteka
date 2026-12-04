package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kettarry/phonoteka/internal/appservice"
	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/session"
	"github.com/kettarry/phonoteka/internal/store"
	"github.com/kettarry/phonoteka/internal/torrent"
)

func TestAtomicSaveRetainsExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "book.zip")
	if err := os.WriteFile(path, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		err := atomicSave(ctx, path, func(w *os.File) error {
			if _, err := io.WriteString(w, "partial"); err != nil {
				return err
			}
			if cancelled {
				cancel()
				return nil
			}
			return errors.New("transfer failed")
		})
		cancel()
		b, readErr := os.ReadFile(path)
		files, dirErr := os.ReadDir(dir)
		if err == nil || string(b) != "prior" || readErr != nil || dirErr != nil || len(files) != 1 {
			t.Fatalf("save error %v, result %s, files %v", err, b, files)
		}
	}
}

func TestProtocolRejectsVersionAndOversizedInput(t *testing.T) {
	var out strings.Builder
	if err := serve(strings.NewReader("{\"v\":2,\"id\":\"old\",\"op\":\"search\",\"query\":\"abc\"}\n"), &out, nil, true, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"type":"error"`) {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := serve(strings.NewReader(strings.Repeat("x", 70000)), &out, nil, true, ""); err == nil {
		t.Fatal("accepted oversized input")
	}
}

func TestOversizedSourceResultLeavesConnectionUsable(t *testing.T) {
	var out strings.Builder
	h := helper{out: json.NewEncoder(&out), searches: map[string]string{"source": "demo"}, downloads: make(map[string]map[string]download)}
	item := search.Recording{Title: strings.Repeat("<", 400000), Direct: "https://archive.org/book.zip"}
	if err := h.results(t.Context(), "demo", "source", search.Result{Items: []search.Recording{item}}); err == nil {
		t.Fatal("oversized source result accepted")
	}
	if len(h.downloads) != 0 || out.Len() != 0 {
		t.Fatal("unpublished download or oversized frame")
	}
	h.emit(event{Type: "ready"})
	if !strings.Contains(out.String(), `"type":"ready"`) {
		t.Fatal("connection not usable")
	}
}

func checkFixtureRecordings(t *testing.T, rows map[string]recording) {
	t.Helper()
	ivan := []string{"Иван Иванов"}
	anna := []string{"Анна Петрова"}
	for _, want := range []struct {
		source, page, duration, origin, filename, torrentFilename string
		readers                                                   []string
		candidate, requiresLogin                                  bool
	}{
		{source: "librivox", page: "https://librivox.org/detstvo-test/", duration: "03:10:00", origin: "site", readers: ivan, filename: "Детство.zip", torrentFilename: "Детство.torrent"},
		{source: "rutor", page: "https://rutor.info/torrent/102", duration: "02:54:00", origin: "site", readers: []string{"Анна Петрова", "Иван Иванов"}, filename: "Детство.torrent"},
		{source: "rutracker", page: "https://rutracker.org/forum/viewtopic.php?t=101", duration: "03:10:00", origin: "catalog", readers: anna, candidate: true},
		{source: "kinozal", page: "https://kinozal.me/details.php?id=101", duration: "03:10:00", origin: "catalog", readers: anna, requiresLogin: true, filename: "Детство.torrent"},
		{source: "nnmclub", page: "https://nnmclub.to/forum/viewtopic.php?t=101", duration: "03:10:00", origin: "site", readers: ivan, filename: "Детство.torrent"},
	} {
		got := rows[want.source]
		if got.Title != "Детство" || got.Author != "Лев Толстой" || got.Duration != want.duration ||
			got.Size == nil || *got.Size != 100<<20 || (want.source != "rutor" && got.Seeds != nil) ||
			!slices.Equal(got.Readers, want.readers) || !slices.Equal(got.Matched, want.readers) {
			t.Errorf("%s: unexpected recording metadata: %+v", want.source, got)
		}
		if got.Page != want.page || got.Origin != want.origin || got.Candidate != want.candidate ||
			got.RequiresLogin != want.requiresLogin || got.Filename != want.filename || got.TorrentFilename != want.torrentFilename {
			t.Errorf("%s: unexpected recording origin or download options: %+v", want.source, got)
		}
	}
}

func TestFixtureFiveSourcesSearchRetrySaveAndSettings(t *testing.T) {
	s, cleanup, err := newFixture()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	input, commands := io.Pipe()
	events, output := io.Pipe()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(input, output, s, true, ""); output.Close() }()
	decoder := json.NewDecoder(events)
	encoder := json.NewEncoder(commands)
	send := func(r request) {
		t.Helper()
		r.V = 1
		if err := encoder.Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	next := func() event {
		t.Helper()
		var e event
		if err := decoder.Decode(&e); err != nil || e.V != 1 {
			t.Fatal(e, err)
		}
		return e
	}
	fin := func() event {
		t.Helper()
		for {
			e := next()
			if e.Type == "done" || e.Type == "error" {
				return e
			}
		}
	}
	defer func() {
		commands.Close()
		io.Copy(io.Discard, events)
		if err := <-stopped; err != nil {
			t.Error(err)
		}
		events.Close()
	}()
	if e := next(); e.Type != "ready" {
		t.Fatal(e)
	}
	send(request{ID: "cfg", Op: "settings"})
	cfg := fin()
	if len(cfg.Sources) != 5 {
		t.Fatal(cfg)
	}
	loginPages := map[string]string{
		"rutracker": "https://rutracker.org/forum/login.php",
		"kinozal":   "https://kinozal.me/login.php",
		"nnmclub":   "https://nnmclub.to/forum/login.php",
	}
	for _, src := range cfg.Sources {
		wantPage, hasAccount := loginPages[src.ID]
		if src.Account != hasAccount || src.LoginPage != wantPage {
			t.Fatalf("login info %+v", src)
		}
		send(request{ID: "search-" + src.ID, Op: "search", Source: src.ID, Query: "Детство", Readers: []string{"Иван", "Анна"}, Mode: "any"})
	}
	rows := map[string]recording{}
	var failure bool
	for count := 0; count < 5; {
		e := next()
		switch e.Type {
		case "done":
			count++
		case "results":
			if e.Failed == nil || e.Items == nil || e.Notes == nil {
				t.Fatal(e)
			}
			if e.Source == "nnmclub" && *e.Failed && len(*e.Items) == 0 && slices.Equal(*e.Notes, []string{"Источник не ответил. Проверьте подключение и повторите поиск."}) {
				failure = true
				continue
			}
			if len(*e.Items) != 1 || *e.Failed || len(*e.Notes) != 0 {
				t.Fatal(e)
			}
			rows[e.Source] = (*e.Items)[0]
		default:
			t.Fatal(e)
		}
	}
	book := rows["librivox"]
	zero := rows["rutor"]
	if !failure || zero.ID == book.ID || zero.Seeds == nil || *zero.Seeds != 0 || zero.Observed == nil {
		t.Fatal(rows, failure)
	}
	send(request{ID: "retry", Op: "search", Source: "nnmclub", Readers: []string{"Иван"}, Mode: "all"})
	result := next()
	if result.Type != "results" || result.Failed == nil || *result.Failed || result.Items == nil || len(*result.Items) != 1 || result.Notes == nil || len(*result.Notes) != 0 || result.Source != "nnmclub" {
		t.Fatal(result)
	}
	fin()
	rows[result.Source] = (*result.Items)[0]
	checkFixtureRecordings(t, rows)
	dir := t.TempDir()
	for _, kind := range []string{"audio", "torrent"} {
		path := filepath.Join(dir, kind)
		send(request{ID: "save-" + kind, Op: "save", Item: book.ID, Path: path, Kind: kind})
		if first := next(); first.Type != "progress" || first.Bytes == nil {
			t.Fatal(first)
		}
		if done := fin(); done.Type != "done" {
			t.Fatal(done)
		}
		if kind == "audio" {
			z, err := zip.OpenReader(path)
			if err != nil {
				t.Fatal(err)
			}
			z.Close()
		} else {
			data, err := os.ReadFile(path)
			if err != nil || torrent.Validate(data) != nil {
				t.Fatal(err)
			}
		}
	}
	// Supersede a slow operation on one source while using a different source's results.
	send(request{ID: "first", Op: "search", Source: "rutor", Query: "Детство"})
	send(request{ID: "second", Op: "search", Source: "rutor", Readers: []string{"Иван Иванов", "Анна"}, Mode: "all"})
	send(request{ID: "during", Op: "save", Item: book.ID, Path: filepath.Join(dir, "parallel.torrent"), Kind: "torrent"})
	terminal := map[string]string{}
	for len(terminal) < 3 {
		e := next()
		switch e.Type {
		case "done", "error":
			terminal[e.ID] = e.Type
		case "results":
			if e.ID != "second" || e.Items == nil || len(*e.Items) != 1 || len((*e.Items)[0].Matched) != 2 {
				t.Fatal(e)
			}
		case "progress":
			if e.ID != "during" {
				t.Fatal(e)
			}
		default:
			t.Fatal(e)
		}
	}
	if terminal["first"] != "error" || terminal["second"] != "done" || terminal["during"] != "done" {
		t.Fatal(terminal)
	}

	send(request{ID: "same", Op: "search", Source: "librivox", Readers: []string{"Иван Иванов"}})
	result = next()
	if result.Items == nil || len(*result.Items) != 1 || (*result.Items)[0].ID != book.ID {
		t.Fatal("unstable recording", result)
	}
	fin()
	catalog := rows["kinozal"]
	if !catalog.RequiresLogin || !strings.HasSuffix(catalog.Filename, ".torrent") {
		t.Fatal("missing account download", catalog)
	}
	catalogPath := filepath.Join(dir, "catalog.torrent")
	send(request{ID: "guest", Op: "save", Kind: "torrent", Item: catalog.ID, Path: catalogPath})
	if e := fin(); e.Type != "error" || e.Code != "login_required" || e.Source != "kinozal" {
		t.Fatal(e)
	}
	if _, err := os.Lstat(catalogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file created by failed download: %v", err)
	}
	for _, action := range []string{"status", "login", "logout"} {
		send(request{ID: "session-" + action, Op: "session", Source: "kinozal", Action: action})
		e := fin()
		if e.Saved == nil || *e.Saved != (action == "login") {
			t.Fatal(e)
		}
		if action == "login" {
			send(request{ID: "connected", Op: "save", Kind: "torrent", Item: catalog.ID, Path: catalogPath})
			if e := fin(); e.Type != "done" {
				t.Fatal("retry after login", e)
			}
			data, err := os.ReadFile(catalogPath)
			if err != nil || torrent.Validate(data) != nil {
				t.Fatal("invalid catalog torrent", err)
			}
		}
	}
	var sources []store.Source
	for _, src := range cfg.Sources {
		sources = append(sources, store.Source{ID: src.ID, Enabled: src.ID != "librivox"})
	}
	send(request{ID: "prefs", Op: "setSources", Sources: sources})
	if e := fin(); e.Type != "done" || slices.ContainsFunc(e.Sources, func(s sourceState) bool { return s.ID == "librivox" && s.Enabled }) {
		t.Fatal(e)
	}
	send(request{ID: "off", Op: "save", Item: book.ID, Path: filepath.Join(dir, "disabled")})
	if e := fin(); e.Type != "error" {
		t.Fatal(e)
	}
	send(request{ID: "cancel-me", Op: "search", Source: "rutor", Query: "Детство"})
	send(request{ID: "cancel-me", Op: "cancel"})
	if e := next(); e.Type != "error" || e.ID != "cancel-me" {
		t.Fatal(e)
	}
	// Stopping a retry leaves its previously visible row selectable in the window.
	stoppedPath := filepath.Join(dir, "stopped-retry.torrent")
	send(request{ID: "kept", Op: "save", Item: zero.ID, Path: stoppedPath, Kind: "torrent"})
	if e := fin(); e.Type != "done" {
		t.Fatal("stopped retry invalidated the displayed download", e)
	}
	kept, err := os.ReadFile(stoppedPath)
	if err != nil || torrent.Validate(kept) != nil {
		t.Fatal("previously displayed file was not saved", err)
	}
	// Even a reply already written to the pipe might be ignored by the GUI
	// when Stop precedes delivery on the main queue.
	send(request{ID: "new-empty", Op: "search", Source: "rutor", Query: "Другая"})
	if e := next(); e.Items == nil || len(*e.Items) != 0 {
		t.Fatal(e)
	}
	fin()
	send(request{ID: "visible", Op: "save", Kind: "torrent", Item: zero.ID, Path: filepath.Join(dir, "queued.torrent")})
	if e := fin(); e.Type != "done" {
		t.Fatal(e)
	}
	send(request{ID: "close-me", Op: "search", Source: "rutor", Query: "Детство"})
	commands.Close()
	// In-flight work is cancelled when the app exits.
	if e := next(); e.Type != "error" {
		t.Fatal(e)
	}
}

func TestLoginBrowserHandoffKeepsSessionState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tracker-login")
	t.Setenv("PHONOTEKA_BROWSER_HANDOFF", "1")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$PHONOTEKA_BROWSER_HANDOFF\" = 1 ] && exit 4\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := appservice.New(p, nil, nil, session.New(dir, path))
	var out strings.Builder
	h := helper{service: s, out: json.NewEncoder(&out), active: make(map[string]context.CancelFunc)}
	h.dispatch(t.Context(), request{V: 1, ID: "manual", Op: "session", Action: "login", Source: "rutracker"})
	h.workers.Wait()
	var e event
	if err := json.Unmarshal([]byte(out.String()), &e); err != nil || e.Type != "done" || !e.External || e.Saved != nil || e.ID != "manual" {
		t.Fatalf("unexpected handoff event %s (%v)", out.String(), err)
	}
}

func TestCatalogCoverRequestsRespectSourceAndTopic(t *testing.T) {
	s, cleanup, err := newFixture()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	const cover = "https://i129.fastpic.org/big/2026/1116/cf/684aea35ab7f3ab183ae3e507058c7cf.jpg"
	calls := 0
	h := helper{service: s, topicCovers: map[string]func(context.Context, string) string{
		"rutracker": func(_ context.Context, id string) string {
			calls++
			if id != "6938702" {
				t.Errorf("wrong topic %q", id)
			}
			return cover
		},
	}}
	if got := h.catalogCover(t.Context(), "rutracker", "6938702"); got != cover {
		t.Fatal(got)
	}
	sources := s.Settings().Sources
	for i := range sources {
		if sources[i].ID == "rutracker" {
			sources[i].Enabled = false
		}
	}
	if err := s.SaveSettings(store.Settings{Sources: sources}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"rutracker", "6938702"}, {"rutracker", "link"}, {"unknown", "1"}} {
		if got := h.catalogCover(t.Context(), tc[0], tc[1]); got != "" {
			t.Fatal(got)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
