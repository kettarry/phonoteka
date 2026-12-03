package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
)

type trackerSite struct {
	id, host, searchPath, cardPath, filePath string
	cardQuery, fileQuery                     string
	form, listing, card, empty               string
	adapter                                  func(*http.Client) model.Adapter
}

type trackerTransport struct {
	site                    trackerSite
	empty, offline, badFile bool
	downloads               int
}

func (f *trackerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s := f.site
	if r.URL.Scheme != "https" || r.URL.Host != s.host {
		return nil, fmt.Errorf("unexpected tracker %q", r.URL.Host)
	}
	body := ""
	switch {
	case r.URL.Path == s.searchPath && s.form != "" && r.Method == http.MethodGet:
		body = s.form
	case r.URL.Path == s.searchPath:
		if f.offline {
			return nil, fmt.Errorf("fixture offline")
		}
		body = s.listing
		if f.empty {
			body = s.empty
		}
	case r.URL.Path == s.cardPath && r.URL.RawQuery == s.cardQuery:
		body = s.card
	case r.URL.Path == s.filePath && r.URL.RawQuery == s.fileQuery:
		f.downloads++
		body = meta
		if f.badFile {
			body = "d4:infodee"
		}
	default:
		return nil, fmt.Errorf("unexpected method, path or recording ID")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
}

func trackerPost(t *testing.T, app http.Handler, path string, payload map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, e := json.Marshal(payload)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768"+path, strings.NewReader(string(body)))
	r.Header.Set("X-Media-Search", "1")
	r.Header.Set("Origin", "http://127.0.0.1:8768")
	reply := httptest.NewRecorder()
	app.ServeHTTP(reply, r)
	return reply
}

func TestTrackerSearchDownloadAndRetry(t *testing.T) {
	const book = "Тихая река"
	const credit = "Мария Читатель"
	const info = "Автор: Автор Книги<br>Читает: Мария Читатель<br>Язык озвучки: русский"
	sites := []trackerSite{
		{id: "rutracker", host: "rutracker.org", searchPath: "/forum/tracker.php", cardPath: "/forum/viewtopic.php", filePath: "/forum/dl.php", cardQuery: "t=111", fileQuery: "t=111",
			listing: `<table id="tor-tbl"><tr><td class="f-name-col"><a href="viewforum.php?f=402">Аудиокниги</a></td><td class="t-title-col"><a class="tLink" href="viewtopic.php?t=111">Тихая река</a></td><td class="tor-size"><a class="tr-dl" href="dl.php?t=111">DL</a></td></tr></table>`,
			empty:   `<table id="tor-tbl"><tr><td>Ничего не найдено</td></tr></table>`, card: `<div class="post_body">` + info + `</div>`, adapter: func(c *http.Client) model.Adapter { return source.NewRuTracker(c) }},
		{id: "kinozal", host: "kinozal.me", searchPath: "/browse.php", cardPath: "/details.php", filePath: "/download.php", cardQuery: "id=222", fileQuery: "id=222",
			listing: `<table><tr><td class=bt><img onclick="cat(2)"></td><td class=nam><a href="/details.php?id=222">Тихая река</a></td><td>12</td><td>4 ГБ</td><td class=sl_s>0</td></tr></table>`,
			empty:   `<p>Найдено 0 раздач</p>`, card: `<div class="lbls"><h2>` + info + `</h2></div>`, adapter: func(c *http.Client) model.Adapter { return source.NewKinozal(c) }},
		{id: store.DirectNNM, host: "nnmclub.to", searchPath: "/forum/tracker.php", cardPath: "/forum/viewtopic.php", filePath: "/forum/download.php", cardQuery: "t=333", fileQuery: "id=444",
			form:    `<form method=post action="tracker.php"><input name=nm><select multiple name="f[]"><option value=735>Аудиокниги</option></select></form>`,
			listing: `<table><tr><td>1</td><td><a href="tracker.php?f=735">Аудиокниги</a></td><td><a href="viewtopic.php?t=333">Тихая река</a></td><td>Автор раздачи</td><td><a href="download.php?id=444">DL</a></td><td>20 MB</td><td class=seedmed title=Seeders>1</td></tr></table>`,
			empty:   `<p>Результатов поиска: 0 (max: 50)</p>`, card: `<div class=postbody>` + info + `</div>`, adapter: func(c *http.Client) model.Adapter { return source.NewNNMClubWithClient(c) }},
	}

	for _, site := range sites {
		t.Run(site.id, func(t *testing.T) {
			dir := t.TempDir()
			prefs, err := store.OpenPreferences(dir)
			if err != nil {
				t.Fatal(err)
			}
			idx, err := store.OpenIndex(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			transport := &trackerTransport{site: site}
			app := New("8768", prefs, search.New(idx), func(_ context.Context, id string) (model.Adapter, error) {
				if id != site.id {
					t.Errorf("factory called with source %q", id)
				}
				return site.adapter(&http.Client{Transport: transport}), nil
			}, nil)
			find := func(query string) search.Result {
				t.Helper()
				reply := trackerPost(t, app, "/api/search", map[string]string{"source": site.id, "query": query})
				var result search.Result
				if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &result) != nil {
					t.Fatalf("search status %d, body %s", reply.Code, reply.Body)
				}
				return result
			}

			transport.empty = true
			if r := find("Другая запись"); r.Failed || len(r.Items) != 0 {
				t.Fatalf("empty search: %+v", r)
			}
			transport.empty = false
			result := find(book)
			if result.Failed || len(result.Items) != 1 {
				t.Fatalf("search: %+v", result)
			}
			item := result.Items[0]
			if item.Cached || item.Title != book || !slices.Equal(item.Readers, []string{credit}) {
				t.Fatalf("record: %+v", item)
			}
			page := "https://" + site.host + site.cardPath + "?" + site.cardQuery
			if item.PageURL != page {
				t.Fatalf("release page %q, want %q", item.PageURL, page)
			}
			digest, err := hex.DecodeString(item.Download)
			if err != nil || len(digest) != 32 {
				t.Fatalf("unexpected local handle %q", item.Download)
			}
			payload := map[string]string{"id": item.Download}
			transport.badFile = true
			if r := trackerPost(t, app, "/api/download", payload); r.Code != 422 {
				t.Fatalf("invalid metainfo returned %d", r.Code)
			}
			transport.badFile = false
			r := trackerPost(t, app, "/api/download", payload)
			disposition, params, err := mime.ParseMediaType(r.Header().Get("Content-Disposition"))
			if r.Code != 200 || r.Header().Get("Content-Type") != "application/x-bittorrent" || r.Body.String() != meta || err != nil || disposition != "attachment" || params["filename"] != book+".torrent" || transport.downloads != 2 {
				t.Fatalf("torrent %d headers %v, downloads %d", r.Code, r.Header(), transport.downloads)
			}

			transport.offline = true
			failed := find(book)
			if !failed.Failed || len(failed.Notes) == 0 || len(failed.Items) != 1 || !failed.Items[0].Cached || failed.Items[0].PageURL != page {
				t.Fatalf("offline search: %+v", failed)
			}
			transport.offline = false
			retry := find(book)
			if retry.Failed || len(retry.Items) != 1 || retry.Items[0].Cached || retry.Items[0].Download != item.Download {
				t.Fatalf("retried search: %+v", retry)
			}
			// A public listing may identify a Russian recording while the detail
			// page and download require a browser login.
			guestQuery := "t=555"
			if site.id == "kinozal" {
				guestQuery = "id=555"
			}
			transport.site.cardQuery = guestQuery
			listing := strings.ReplaceAll(site.listing, site.cardQuery, guestQuery)
			guestPage := "https://" + site.host + site.cardPath + "?" + guestQuery
			transport.site.listing = strings.ReplaceAll(listing, book, "Другая книга [RUS] [MP3] [AAC]")
			transport.site.card = `<form><input type=password></form>`
			listed := find("Другая книга")
			if !listed.Failed || len(listed.Items) != 1 || listed.Items[0].PageURL != guestPage || listed.Items[0].Download != "" {
				t.Fatalf("gated release: %+v", listed)
			}
			for _, title := range []string{"Без метки", "Два языка [RUS] [ENG]", "Перевод [RUS] [JPN]", "Дубляж [RUS] [PT]"} {
				transport.site.listing = strings.ReplaceAll(listing, book, title)
				if r := find(title); !r.Failed || len(r.Items) != 0 {
					t.Fatalf("unverified listing: %+v", r)
				}
			}
		})
	}
}
