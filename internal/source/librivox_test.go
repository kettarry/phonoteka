package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestLibriVoxReaderSearchDownload(t *testing.T) {
	a := NewLibriVox()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/advanced_search":
			if r.Header.Get("X-Requested-With") != "XMLHttpRequest" || r.URL.Query().Get("recorded_language") != "54" {
				t.Error("unexpected catalog request")
			}
			results := "No results found"
			if r.URL.Query().Get("reader") == "yakovlev" {
				results = `<li><a href="https://librivox.org/russian-book/" class="book-cover"></a><p class="book-meta">Complete | Russian</p></li>`
			}
			b, _ := json.Marshal(map[string]string{"status": "SUCCESS", "results": results})
			return response(string(b)), nil
		case "/russian-book/":
			return response(`<a class="download-cover" href="https://archive.org/download/id/cover.jpg">Download cover art</a><h1>Детство</h1><p class="book-page-author"><a>Leo Tolstoy <span>(1828 - 1910)</span></a><a>Doe, Jane</a></p><p class="book-page-genre"><span>Language:</span> Russian</p><dl><dt>Read by:</dt><dd><a href="https://librivox.org/reader/2">Иван Иванов</a></dd><dt>Meta Coordinator:</dt><dd><a href="https://librivox.org/reader/3">Редактор</a></dd><dt>Download torrent</dt><dd><a href="https://www.archive.org/download/test/test.torrent">Torrent</a></dd><dt>Running Time:</dt><dd>3:30:37</dd><dt>Zip file size:</dt><dd>97 MB</dd><dt>Whole book (zip file)</dt><dd><a href="https://archive.org/compress/test/formats=64KBPS MP3&amp;file=/test.zip">Download</a></dd></dl><table><tr><td><a href="https://librivox.org/reader/295">Yakovlev Valery</a></td></tr></table>`), nil
		case "/download/test/test.torrent":
			return response("metadata"), nil
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			return response(""), nil
		}
	})
	rows, notes, err := a.Search(t.Context(), "audiobook", "", []string{"Валерий Яковлев"})
	if err != nil || len(notes) != 0 || len(rows) != 1 {
		t.Fatalf("rows=%+v notes=%v err=%v", rows, notes, err)
	}
	item := rows[0]
	if item.CoverURL != "https://archive.org/download/id/cover.jpg" {
		t.Fatal(item.CoverURL)
	}
	if item.ID != "russian-book" || item.Author != "Leo Tolstoy, Doe, Jane" || !slices.Equal(item.Authors, []string{"Leo Tolstoy", "Doe, Jane"}) || len(item.Readers) != 2 || slices.Contains(item.Readers, "Редактор") || !slices.Equal(item.ReaderAliases["Yakovlev Valery"], []string{"Валерий Яковлев"}) || item.Size == nil || *item.Size != 97*1024*1024 || item.SizeLabel != "ZIP" || !strings.Contains(item.Direct, "%20") {
		t.Fatalf("%+v", item)
	}
	b, e := a.Download(t.Context(), item.Torrent)
	if string(b) != "metadata" || e != nil {
		t.Fatalf("%q %v", b, e)
	}
	for _, bad := range []string{"https://archive.org.example/file.torrent", "https://guest@archive.org/file.torrent", "https://archive.org:9000/file.torrent", "https://archive.org/book.zip"} {
		if _, e := a.Download(t.Context(), bad); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestLibriVoxPartialSearch(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		failedPage, failedReader bool
		cards                    []string
		wantRows                 int
		wantErr                  bool
	}{
		{"unavailable card", false, false, []string{"ok", "fail"}, 1, true},
		{"all cards unavailable", false, false, []string{"fail"}, 0, true},
		{"unrecognized card", false, false, []string{"changed"}, 0, true},
		{"unconfirmed recording language", false, false, []string{"foreign"}, 0, false},
		{"one reader lookup unavailable", false, true, []string{"ok"}, 1, true},
		{"one reader unavailable and other empty", false, true, nil, 0, true},
		{"second catalog page unavailable", true, false, []string{"ok"}, 1, true},
		{"empty catalog", false, false, nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewLibriVox()
			a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/advanced_search":
					q := r.URL.Query()
					if (tc.failedReader && q.Get("reader") == "bob") || (tc.failedPage && q.Get("search_page") == "2") {
						return nil, errors.New("private upstream token")
					}
					var entries []string
					for _, card := range tc.cards {
						entries = append(entries, fmt.Sprintf(`<li><a href="https://librivox.org/%s/" class="book-cover"></a><p class="book-meta">Complete | Russian</p></li>`, card))
					}
					list := strings.Join(entries, "")
					if list == "" {
						list = "No results found"
					}
					paging := ""
					if tc.failedPage {
						paging = `<a data-page_number="2">2</a>`
					}
					body, _ := json.Marshal(map[string]string{"status": "SUCCESS", "results": list, "pagination": paging})
					return response(string(body)), nil
				case "/ok/":
					return response(`<h1>Книга</h1><p class="book-page-genre">Language: Russian</p>`), nil
				case "/foreign/":
					return response(`<h1>Foreign book</h1><p class="book-page-genre">Language: English</p>`), nil
				case "/changed/":
					return response(`<h1>Under maintenance</h1>`), nil
				case "/fail/":
					return nil, errors.New("private upstream token")
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					return response(""), nil
				}
			})
			query := "Книга"
			var readers []string
			if tc.failedReader {
				query = ""
				readers = []string{"Ann", "Bob"}
			}
			rows, notes, err := a.Search(t.Context(), "audiobook", query, readers)
			if len(rows) != tc.wantRows || (err != nil) != tc.wantErr {
				t.Fatalf("rows %v notes %v error %v", rows, notes, err)
			}
			if err != nil {
				var safe interface{ PublicMessage() string }
				if !errors.As(err, &safe) || strings.Contains(safe.PublicMessage()+strings.Join(notes, " "), "private upstream token") {
					t.Fatal("unsafe search error")
				}
			}
		})
	}
}

func TestLibriVoxSavedEditionCover(t *testing.T) {
	const poster = "https://ia601005.us.archive.org/13/items/LibrivoxCdCoverArt33/dubrovsky_1411.jpg"
	site := NewLibriVox()
	calls := 0
	site.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://librivox.org/dubrovsky-by-alexander-pushkin/" {
			t.Fatal(r.URL)
		}
		return response(`<h1>Дубровский</h1><p class="book-page-genre">Language: Russian</p><a class="download-cover" href="` + poster + `">Download cover art</a>`), nil
	})
	if got := site.TopicCover(t.Context(), "../other"); got != "" || calls != 0 {
		t.Fatal(got, calls)
	}
	if got := site.TopicCover(t.Context(), "dubrovsky-by-alexander-pushkin"); got != poster || calls != 1 {
		t.Fatal(got, calls)
	}
}
