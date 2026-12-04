package source

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/store"
)

func catalogRow(forum string, id int, title string) string {
	return fmt.Sprintf("%q;%q;%q;%q;%q;%q;%q\r\n", forum, "[Аудио] Проза", fmt.Sprint(id), "hash", title, "1234", "2016-01-01 10:00:00")
}

func TestRuTrackerCatalogSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "книги #1.sqlite")
	valid := catalogRow("490", 989657, "Роулинг Дж.К. - Гарри Поттер и философский камень [Александр Клюквин, 2006, 128 kbps] [Язык озвучки: не указан]")
	valid += catalogRow("490", 2844755, "Роулинг - Гарри Поттер и философский камень [RUS] [Кулагин Леонид, 2001, 128-192 kbps]")
	valid += catalogRow("490", 3, "Чёрная книга [Читает: Иван Петров]")
	foreign := catalogRow("490", 4, "Гарри Поттер [ENG] [Иван Петров, 192 kbps]")
	foreign += catalogRow("490", 5, "Гарри Поттер [Язык озвучки: немецкий]")
	foreign += catalogRow("490", 7, "Книга [RUS] [Украинский] [Читает: Иван Петров]")
	foreign += catalogRow("490", 8, "Книга [RUS, Украинский язык, MP3]")
	otherForum := catalogRow("12345", 6, "Гарри Поттер [MP3]")
	n, err := ImportRuTrackerCatalog(t.Context(), path, strings.NewReader(valid), strings.NewReader(foreign+otherForum))
	if err != nil || n != 3 {
		t.Fatalf("import = %d, %v", n, err)
	}
	a := NewRuTrackerCatalog(path)
	items, _, err := a.Search(t.Context(), "audiobook", "Камень ГАРРИ", []string{"Клюквин Александр", "Леонид Кулагин"})
	if err != nil || len(items) != 2 {
		t.Fatalf("search = %+v, %v", items, err)
	}
	known, unknown := items[0], items[1]
	if known.ID != "2844755" || known.Details["language_unverified"] == true {
		t.Fatalf("unexpected Russian release %+v", known)
	}
	if unknown.Author != "Роулинг Дж.К." || known.Author != "" {
		t.Fatal("unexpected author inferred from catalog title", known.Author, unknown.Author)
	}
	if unknown.PageURL != "https://rutracker.org/forum/viewtopic.php?t=989657" || unknown.Details["language_unverified"] != true || len(unknown.Readers) != 1 || unknown.Readers[0] != "Александр Клюквин" || unknown.Size == nil || *unknown.Size != 1234 || unknown.Torrent != "" || unknown.HasTorrent || unknown.Seeds != nil || unknown.Observed != nil {
		t.Fatalf("unexpected historical release %+v", unknown)
	}
	for _, q := range []struct{ term, reader, id string }{
		{"черная", "", "3"}, {"", "петров иван", "3"}, {"Гарри", "Роулинг", ""}, {"Поттер OR", "", ""},
	} {
		var readers []string
		if q.reader != "" {
			readers = []string{q.reader}
		}
		items, _, err := a.Search(t.Context(), "audiobook", q.term, readers)
		if err != nil || q.id == "" && len(items) != 0 || q.id != "" && (len(items) != 1 || items[0].ID != q.id) {
			t.Errorf("%+v => %+v, %v", q, items, err)
		}
	}
}

func TestRuTrackerCatalogKeepsLastCompleteIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.sqlite")
	a := NewRuTrackerCatalog(path)
	if _, _, err := a.Search(t.Context(), "audiobook", "Книга", nil); err == nil {
		t.Fatal("missing catalog reported success")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("search created index: %v", err)
	}
	good := catalogRow("490", 1, "Книга")
	if _, err := ImportRuTrackerCatalog(t.Context(), path, strings.NewReader(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []io.Reader{strings.NewReader(catalogRow("490", 2, "Замена") + "broken;file"), strings.NewReader("")} {
		if _, err := ImportRuTrackerCatalog(t.Context(), path, bad); err == nil {
			t.Fatal("broken import succeeded")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ImportRuTrackerCatalog(ctx, path, strings.NewReader(good)); err == nil {
		t.Fatal("cancelled import succeeded")
	}
	items, _, err := a.Search(t.Context(), "audiobook", "Книга", nil)
	files, _ := os.ReadDir(dir)
	if err != nil || len(items) != 1 || items[0].ID != "1" || len(files) != 1 {
		t.Fatalf("index after failure = %+v, %v; files = %v", items, err, files)
	}
}

func TestRuTrackerCatalogKeepsOlderJointReadingAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	var csv strings.Builder
	csv.WriteString(catalogRow("490", 1, "Книга [Александр Клюквин, Леонид Кулагин, MP3]"))
	for id := 2; id <= 123; id++ {
		// The second reader also occurs in the title, outside the actual credits.
		csv.WriteString(catalogRow("490", id, "Книга о Леониде. Леонид Кулагин [Александр Клюквин, MP3]"))
	}
	if _, err := ImportRuTrackerCatalog(t.Context(), path, strings.NewReader(csv.String())); err != nil {
		t.Fatal(err)
	}
	index, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	library := search.New(index)
	tracker := NewRuTrackerCatalog(path)
	readers := []string{"Клюквин Александр", "Кулагин Леонид"}
	for _, tc := range []struct {
		mode string
		want int
	}{{"all", 1}, {"any", 100}} {
		got, err := library.Find(t.Context(), "rutracker", tracker, "audiobook", "Книга", readers, tc.mode)
		if err != nil || got.Failed || len(got.Candidates) != tc.want {
			t.Fatalf("%s: candidates=%d, failed=%v, err=%v", tc.mode, len(got.Candidates), got.Failed, err)
		}
		if got.Candidates[0].ReleaseID != "1" || len(got.Candidates[0].Matched) != 2 {
			t.Fatalf("%s: first item = %+v", tc.mode, got.Candidates[0])
		}
	}
}
