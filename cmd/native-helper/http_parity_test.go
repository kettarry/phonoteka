package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"gitlab.com/kettary/media-search/internal/appservice"
	"gitlab.com/kettary/media-search/internal/httpapi"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/store"
)

// Compare the public web API with events delivered over the native pipe. A
// second fixture index reproduces the same first search, including NNM's failure.
func compareWebSearch(t *testing.T, native map[string]event, retry event) {
	t.Helper()
	s, close, err := newFixture()
	if err != nil {
		t.Fatal(err)
	}
	defer close()
	h := httpapi.WithService("8768", s)
	compare := func(e event, query string, readers []string, mode string) {
		t.Helper()
		payload, err := json.Marshal(request{Source: e.Source, Query: query, Readers: readers, Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768/api/search", bytes.NewReader(payload))
		req.Header.Set("X-Media-Search", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var web search.Result
		if err := json.Unmarshal(rec.Body.Bytes(), &web); err != nil || rec.Code != 200 {
			t.Fatalf("%s HTTP %d: %v", e.Source, rec.Code, err)
		}

		if e.Items == nil || e.Notes == nil || e.Failed == nil || web.Failed != *e.Failed || !slices.Equal(web.Notes, *e.Notes) || len(*e.Items) != len(web.Items)+len(web.Candidates) {
			t.Fatalf("%s: sources disagree on status or result count", e.Source)
		}
		i := 0
		for group, releases := range [][]search.Recording{web.Items, web.Candidates} {
			for _, r := range releases {
				row := (*e.Items)[i]
				i++
				if row.Title != r.Title || row.Author != r.Author || row.Duration != r.Duration || !slices.Equal(row.Readers, r.Readers) || !slices.Equal(row.Matched, r.Matched) || row.Page != r.PageURL || row.Candidate != (group == 1) || !sameNumber(row.Size, r.Size) || !sameNumber(row.Seeds, r.Seeds) {
					t.Fatalf("%s: native %+v, HTTP %+v", e.Source, row, r)
				}
				nativeTorrent := strings.HasSuffix(row.Filename, ".torrent") || row.TorrentFilename != ""
				nativeAudio := strings.HasSuffix(row.Filename, ".zip") || strings.HasSuffix(row.Filename, ".m4b")
				// Only the native app can request an authenticated catalog torrent
				// for a confirmed topic when the guest listing has no download.
				authCatalog := e.Source == "kinozal" && group == 0 && row.Origin == "catalog" && row.RequiresLogin && r.PageURL != ""
				if nativeTorrent != (r.Download != "" || authCatalog) || nativeAudio != (r.Direct != "") {
					t.Fatalf("%s: different available downloads", e.Source)
				}
			}
		}
	}
	for _, src := range s.Settings().Sources {
		compare(native[src.ID], "Детство", []string{"Иван", "Анна"}, "any")
	}
	compare(retry, "", []string{"Иван"}, "all")
}

func sameNumber(a, b *int64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func TestNativeOfflineSearchRetainsIndexedRecording(t *testing.T) {
	dir := t.TempDir()
	p, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	index, err := store.OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	online := true
	rutor := fixtureSource{id: "rutor"}
	service := appservice.New(p, search.New(index), func(context.Context, string) (model.Adapter, error) {
		if !online {
			return nil, errors.New("private upstream failure")
		}
		return &rutor, nil
	}, nil)
	seeded, err := service.Find(t.Context(), "rutor", "Детство", nil, "all")
	if err != nil || len(seeded.Items) != 1 {
		t.Fatal(seeded, err)
	}
	online = false
	input, send := io.Pipe()
	receive, output := io.Pipe()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(input, output, service, false, ""); output.Close() }()
	defer func() {
		send.Close()
		io.Copy(io.Discard, receive)
		if err := <-stopped; err != nil {
			t.Error(err)
		}
		receive.Close()
	}()
	read := json.NewDecoder(receive)
	var ready event
	if err := read.Decode(&ready); err != nil || ready.Type != "ready" {
		t.Fatal(ready, err)
	}
	req := request{V: 1, ID: "offline", Op: "search", Source: "rutor", Mode: "all", Readers: []string{"Анна Петрова", "Иван Иванов"}}
	if err := json.NewEncoder(send).Encode(req); err != nil {
		t.Fatal(err)
	}
	var result event
	if err := read.Decode(&result); err != nil || result.Failed == nil || !*result.Failed || result.Items == nil || len(*result.Items) != 1 || result.Notes == nil || len(*result.Notes) == 0 {
		t.Fatal(result, err)
	}
	row := (*result.Items)[0]
	if row.Origin != "index" || row.Page != seeded.Items[0].PageURL || row.Observed == nil || *row.Observed != *seeded.Items[0].Observed || !slices.Equal(row.Matched, []string{"Анна Петрова", "Иван Иванов"}) || !strings.HasSuffix(row.Filename, ".torrent") {
		t.Fatal(row)
	}
	var done event
	if err := read.Decode(&done); err != nil || done.Type != "done" {
		t.Fatal(done, err)
	}
}
