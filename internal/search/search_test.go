package search

import (
	"context"
	"errors"
	"github.com/kettarry/phonoteka/internal/model"
	"github.com/kettarry/phonoteka/internal/store"
	"slices"
	"testing"
	"time"
)

type sample struct {
	items []model.Item
	err   error
}

func (s sample) Supports(kind string) bool { return kind == "audiobook" || kind == "movie" }
func (s sample) Search(context.Context, string, string, []string) ([]model.Item, []string, error) {
	return s.items, nil, s.err
}
func (s sample) Download(_ context.Context, token string) ([]byte, error) { return []byte(token), nil }
func TestRecordingsStaySeparateOnRetry(t *testing.T) {
	db, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib := New(db)
	src := sample{items: []model.Item{{ID: "a", Title: "Книга", Readers: []string{"Пётр Иванов", "Олег"}, Torrent: "one"}, {ID: "b", Title: "Книга", Author: "Пётр Иванов", Readers: []string{"Олег"}, Torrent: "two"}}}
	readers := []string{"иванов петр", "Олег"}
	ctx := t.Context()
	result, err := lib.Find(ctx, "test", src, "audiobook", "", readers, "all")
	if err != nil || len(result.Items) != 1 || len(result.Items[0].Matched) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	handle := result.Items[0].Download
	_, data, err := lib.Download(ctx, handle, func(s string) model.Adapter { return src })
	if err != nil || string(data) != "one" {
		t.Fatalf("download: %q, %v", data, err)
	}
	src.items = nil
	src.err = errors.New("private upstream error")
	failed, err := lib.Find(ctx, "test", src, "audiobook", "Книга", readers, "any")
	if err != nil || !failed.Failed || len(failed.Items) != 2 || !failed.Items[0].Cached || failed.Notes[0] == src.err.Error() {
		t.Fatalf("%+v %v", failed, err)
	}
	src.err = nil
	src.items = []model.Item{{ID: "1", Title: "Фильм", Details: map[string]any{"year": 2005}}}
	movie, err := lib.Find(ctx, "test", src, "movie", "Фильм", nil, "all")
	if err != nil || len(movie.Items) != 1 || movie.Items[0].Details["year"] != 2005 {
		t.Fatal(movie, err)
	}
}
func TestTitleSearchCacheAndDownloadAfterPartialResponse(t *testing.T) {
	db, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	old := model.Item{ID: "old", Title: "Книга старая", Authors: []string{"Doe, Jane", "Leo Tolstoy"}, Torrent: "old-token"}
	initial := New(db)
	if _, err := initial.Find(ctx, "test", sample{items: []model.Item{old}}, "audiobook", "Книга", nil, "any"); err != nil {
		t.Fatal(err)
	}
	lib := New(db)
	partial := sample{items: []model.Item{{ID: "new", Title: "Книга новая"}}, err: errors.New("upstream incomplete")}
	result, err := lib.Find(ctx, "test", partial, "audiobook", "Книга", nil, "any")
	if err != nil || !result.Failed || len(result.Items) != 2 || result.Items[0].Cached || !result.Items[1].Cached || result.Items[1].Title != old.Title || !slices.Equal(result.Items[1].Authors, old.Authors) {
		t.Fatalf("partial result %+v %v", result, err)
	}
	partial.items = []model.Item{old}
	_, data, err := lib.Download(ctx, result.Items[1].Download, func(string) model.Adapter { return partial })
	if err != nil || string(data) != old.Torrent {
		t.Fatalf("download %q %v", data, err)
	}
	empty, err := lib.Find(ctx, "test", sample{}, "audiobook", "Книга", nil, "any")
	if err != nil || empty.Failed || len(empty.Items) != 0 {
		t.Fatalf("empty result %+v %v", empty, err)
	}
}

func TestOldRuTorDurationOnOfflineSearch(t *testing.T) {
	index, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	const title = "Гарри Поттер и философский камень"
	old := model.Item{
		ID: "42", Title: title,
		Duration: `01:06:36 <a href="/tag/11/" target="_blank"></a><br />`,
	}
	ctx := t.Context()
	err = index.Save(
		ctx, "rutor", "audiobook", []model.Item{old}, time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := New(index).Find(
		ctx, "rutor", sample{err: errors.New("offline")}, "audiobook", title, nil, "all",
	)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("result %+v, error %v", result, err)
	}
	record := result.Items[0]
	if !record.Cached || record.Duration != "" {
		t.Errorf("cached duration %q, cached %v", record.Duration, record.Cached)
	}
}

func TestUnlabelledBookSeparateFromVerifiedCache(t *testing.T) {
	idx, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	lib := New(idx)
	item := model.Item{ID: "52", Title: "Гарри Поттер", Readers: []string{"Чтец"}, Torrent: "attachment", Details: map[string]any{"language_unverified": true}}
	run := func(items []model.Item, fail error, readers []string) Result {
		r, e := lib.Find(t.Context(), "nnmclub", sample{items: items, err: fail}, "audiobook", "Гарри Поттер", readers, "all")
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	found := run([]model.Item{item}, nil, nil)
	if len(found.Items) != 0 || len(found.Candidates) != 1 || found.Candidates[0].SourceItemID != "52" || found.Candidates[0].PageURL != "https://nnmclub.to/forum/viewtopic.php?t=52" || found.Candidates[0].Download != "" {
		t.Fatal(found)
	}
	if got := run([]model.Item{item}, nil, []string{"Другой"}); len(got.Candidates) != 0 {
		t.Fatal(got)
	}
	if got := run(nil, errors.New("offline"), nil); len(got.Items)+len(got.Candidates) != 0 {
		t.Fatal(got)
	}
	confirmed := item
	confirmed.Details = nil
	run([]model.Item{confirmed}, nil, nil)
	if got := run([]model.Item{item}, nil, nil); len(got.Items) != 1 || !got.Items[0].Cached || len(got.Candidates) != 0 {
		t.Fatal(got)
	}
}

func TestNativeRecordingKeepsSourceIdentityObservationAndOrigin(t *testing.T) {
	db, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	l := New(db)
	observed := float64(145000)
	item := model.Item{CoverURL: "https://archive.org/download/detstvo/art.jpg", ID: "detstvo-by-tolstoy", Title: "Детство", Observed: &observed, Details: map[string]any{"origin": "catalog"}}
	adapter := sample{items: []model.Item{item}}
	check := func(want string) {
		t.Helper()
		result, err := l.Find(t.Context(), "librivox", adapter, "audiobook", "Детство", nil, "all")
		if err != nil || len(result.Items) != 1 {
			t.Fatal(err, result)
		}
		rec := result.Items[0]
		if rec.CoverURL != item.CoverURL {
			t.Fatal(rec.CoverURL)
		}
		if rec.Origin != want || rec.Observed == nil || *rec.Observed != observed || rec.SourceItemID != item.ID || rec.PageURL != "https://librivox.org/detstvo-by-tolstoy/" {
			t.Fatalf("%+v", rec)
		}
	}
	check("catalog")
	adapter = sample{err: errors.New("offline")}
	check("index")
}

func TestReleasePage(t *testing.T) {
	for _, tc := range []struct{ source, id, want string }{
		{"nnmclub", "333", "https://nnmclub.to/forum/viewtopic.php?t=333"},
		{"rutor", "26764", "https://rutor.info/torrent/26764"},
		{"kinozal", "2&token=secret", ""},
		{"kinozal", "", ""},
		{"external", "3", ""},
	} {
		if got := ReleasePage(tc.source, tc.id, ""); got != tc.want {
			t.Errorf("ReleasePage(%q, %q): got %q, want %q", tc.source, tc.id, got, tc.want)
		}
	}
}

func TestRuTorListedReleasePage(t *testing.T) {
	for _, page := range []string{
		"https://rutor.is/torrent/42/one",
		"https://rutor.is/torrent/42/%D0%BA%D0%BD%D0%B8%D0%B3%D0%B0",
		"https://rutor.info/torrent/42/another",
	} {
		if got := ReleasePage("rutor", "42", page); got != page {
			t.Errorf("listed page %q returned %q", page, got)
		}
	}
	for _, page := range []string{
		"https://rutor.is/torrent/4242/one",
		"https://rutor.is/torrent/42/..?secret=1",
		"https://rutor.is/torrent/42/%2e%2e",
		"https://rutor.is/torrent/42/a%2Fb",
		"https://fake.invalid/torrent/42/one",
		"https://user@rutor.is/torrent/42/one",
	} {
		if got := ReleasePage("rutor", "42", page); got != "" {
			t.Errorf("unexpected release page %q for %q", got, page)
		}
	}
}
