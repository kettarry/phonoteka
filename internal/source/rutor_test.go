package source

import (
	"context"
	"errors"
	"fmt"
	"github.com/kettarry/phonoteka/internal/model"
	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/store"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Date": {"Tue, 01 Dec 2026 10:00:00 GMT"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestRuTorFavoriteTopicCover(t *testing.T) {
	const poster = "https://s1.hostingkartinok.com/uploads/images/2022/08/1cd8f86869727d7b6761e140d52d516e.png"
	a := NewRuTor()
	calls := 0
	redirect := false
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if (r.URL.Host != "rutor.is" && r.URL.Host != "rutor.info") || r.URL.Path != "/torrent/885102" || r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request to %s", r.URL)
		}
		resp := response(`<div id="details"><img src="` + poster + `"></div>`)
		if redirect {
			resp.StatusCode = http.StatusFound
			resp.Header.Set("Location", "https://example.org/torrent/885102")
		}
		return resp, nil
	})
	for _, invalid := range []string{"", "885102/other", "12345678901234567"} {
		if got := a.TopicCover(t.Context(), invalid); got != "" || calls != 0 {
			t.Fatalf("invalid topic %q made %d requests, returned %q", invalid, calls, got)
		}
	}
	if got := a.TopicCover(t.Context(), "885102"); got != poster || calls != 1 {
		t.Fatalf("poster %q, requests %d", got, calls)
	}
	redirect = true
	if got := a.TopicCover(t.Context(), "885102"); got != "" || calls != 3 {
		t.Fatalf("redirect returned %q, requests %d", got, calls)
	}
	var hosts []string
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		if r.URL.Host == "rutor.is" {
			return nil, errors.New("unavailable")
		}
		return response(`<div id="details"><img src="` + poster + `"></div>`), nil
	})
	if got := a.TopicCover(t.Context(), "885102"); got != poster || !slices.Equal(hosts, []string{"rutor.is", "rutor.info"}) {
		t.Fatal(got, hosts)
	}
	ctx, cancel := context.WithCancel(t.Context())
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "rutor.is" {
			t.Fatal("unexpected mirror after cancellation")
		}
		cancel()
		return nil, ctx.Err()
	})
	if got := a.TopicCover(ctx, "885102"); got != "" {
		t.Fatal(got)
	}
}

func TestRuTorSearchDownload(t *testing.T) {
	a := NewRuTor()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/search/0/11/100/2/зеркала":
			return response(`<div id="index"><table><tr><td><a class="downgif" href="//d.rutor.info/download/26764"></a><a href="/torrent/26764/one">Зеркала</a></td><td>1.20&nbsp;GB</td><td><span class="green">3</span></td></tr></table></div>`), nil
		case "/torrent/26764/one":
			return response(`<table id="details"><tr><td><img src="http://www.vokrug.tv/pic/news_photo/1/6/e/7/medium_16e7a355ae348675b64324108fa9be94.jpeg"><b>Язык:</b> русский<br>Тип: Аудиокнига<br>Исполнитель: Ирина Ерисанова<br>
<span style="color:blue;"><b>Общее время звучания</b></span>:  <span style="color:darkgreen;">11:16:59</span> <a href="/tag/11/" target="_blank"></a><br />
Треклист<br>CD1<br>Время звучания: 01:06:36 &lt;a href=&quot;/tag/11/&quot; target=&quot;_blank&quot;&gt;&lt;/a&gt;&lt;br /&gt;</td></tr><tr><td>Раздают</td><td>2</td></tr><tr><td>Сидер замечен</td><td>01-01-2024 12:00:00</td></tr></table><div id="comments">Язык: английский</div>`), nil
		case "/download/26764":
			if r.URL.Host != "d.rutor.info" {
				t.Errorf("download host %s", r.URL.Host)
			}
			return response("metadata"), nil
		default:
			return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	rows, notes, err := a.Search(t.Context(), "audiobook", "зеркала", nil)
	if err != nil || len(notes) != 0 || len(rows) != 1 {
		t.Fatalf("rows=%+v notes=%v err=%v", rows, notes, err)
	}
	item := rows[0]
	if item.CoverURL != "https://www.vokrug.tv/pic/news_photo/1/6/e/7/medium_16e7a355ae348675b64324108fa9be94.jpeg" {
		t.Fatal(item.CoverURL)
	}
	if item.Duration != "11:16:59" {
		t.Fatalf("duration %q", item.Duration)
	}
	if item.PageURL != "https://rutor.is/torrent/26764/one" {
		t.Fatalf("public page %q", item.PageURL)
	}
	if item.ID != "26764" || item.Title != "Зеркала" || item.Size == nil || *item.Size != 1288490188 || item.Observed == nil || *item.Observed != 1704099600 || item.Seeds == nil || *item.Seeds != 2 || !slices.Equal(item.Readers, []string{"Ирина Ерисанова"}) {
		t.Fatalf("%+v", item)
	}
	b, e := a.Download(t.Context(), item.Torrent)
	if string(b) != "metadata" || e != nil {
		t.Fatalf("%q %v", b, e)
	}
	if _, e = a.Download(t.Context(), "https://example.invalid/torrent"); e == nil {
		t.Error("accepted foreign URL")
	}
}

func TestRuTorDurationWithoutTotal(t *testing.T) {
	for _, tc := range []struct{ card, want string }{
		{"Продолжительность: 03:10", "03:10"},
		{"Продолжительность: 12 часов 8 минут\nТрек-лист:\nВремя звучания: 01:06:36", "12 часов 8 минут"},
		{"Диск 1\nВремя звучания: 01:06:36", ""},
		{"CD1\nВремя звучания: 01:06:36\nCD2\nВремя звучания: 01:12:34", ""},
		{"Время звучания: 01:06:36\nВремя звучания: 01:12:34", ""},
	} {
		if got := rutorDuration(tc.card); got != tc.want {
			t.Errorf("duration of %q = %q, want %q", tc.card, got, tc.want)
		}
	}
}

func TestRuTorSearchDurationFromTitle(t *testing.T) {
	const title = "Книга [RUS] [Аудиокнига] [Продолжительность: 03:10]"
	const listing = `<div id="index"><table><tr><td><a href="/torrent/27/book">` + title +
		`</a></td></tr></table></div>`
	for _, tc := range []struct{ name, card, want string }{
		{"unavailable", "", "03:10"},
		{"only disc time", "CD1<br>Время звучания: 01:23", "03:10"},
		{"total from card", "Общее время звучания: 04:20<br>CD1<br>Время звучания: 01:23", "04:20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := NewRuTor()
			tracker.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasPrefix(r.URL.Path, "/search/") {
					return response(listing), nil
				}
				if tc.card == "" {
					return nil, errors.New("card unavailable")
				}
				return response(`<div id="details">` + tc.card + `</div>`), nil
			})
			items, _, err := tracker.Search(
				t.Context(), "audiobook", "Книга", nil,
			)
			if (err != nil) != (tc.card == "") || len(items) != 1 {
				t.Fatalf("items %+v, error %v", items, err)
			}
			if got := items[0].Duration; got != tc.want {
				t.Errorf("duration %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRuTorEmptyAndMarkupFailure(t *testing.T) {
	for _, tc := range []struct {
		html   string
		failed bool
	}{{`<div id="index"></div>`, false}, {"Login", true}} {
		a := NewRuTor()
		a.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(tc.html), nil })
		rows, _, err := a.Search(t.Context(), "audiobook", "тест", nil)
		if len(rows) != 0 || (err != nil) != tc.failed {
			t.Errorf("%q %v %v", tc.html, rows, err)
		}
	}
}

func TestRuTorBookTypeAfterGenre(t *testing.T) {
	a := NewRuTor()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			return response(`<div id="index"><table><tr><td><a href="/torrent/27/book">Ночная история</a></td></tr></table></div>`), nil
		}
		return response(`<div>Жанр: повесть<br>Тип: Аудиокнига<br>Язык: русский</div>`), nil
	})
	rows, notes, err := a.Search(t.Context(), "audiobook", "история", nil)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v, notes %v, err %v", rows, notes, err)
	}
}

func TestBookSearchDeadline(t *testing.T) {
	for _, name := range []string{"RuTor", "LibriVox"} {
		for _, shortParent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/shortParent=%t", name, shortParent), func(t *testing.T) {
				var adapter model.Adapter
				var client *http.Client
				switch name {
				case "RuTor":
					a := NewRuTor()
					adapter, client = a, a.client
				case "LibriVox":
					a := NewLibriVox()
					adapter, client = a, a.client
				}
				// Inspect the search deadline independently of the per-request deadline.
				client.Timeout = 0
				ctx := t.Context()
				if shortParent {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 80*time.Millisecond)
					defer cancel()
				}
				started := time.Now()
				var calls atomic.Int32
				client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					until, ok := r.Context().Deadline()
					if !ok || until.Sub(started) > 41*time.Second {
						t.Error("request has no overall search deadline")
						return nil, errors.New("no deadline")
					}
					if shortParent {
						parentEnd, _ := ctx.Deadline()
						if !until.Equal(parentEnd) {
							t.Error("request exceeds shorter parent deadline")
							return nil, errors.New("wrong deadline")
						}
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					return nil, errors.New("request failed")
				})
				readers := []string{"Ann", "Bob", "Carl", "Dora", "Erin", "Fay", "Gail", "Hugh", "Ivan", "Jean", "Kate", "Luis"}
				_, _, err := adapter.Search(ctx, "audiobook", "", readers)
				if err == nil || calls.Load() == 0 {
					t.Fatalf("calls=%d err=%v", calls.Load(), err)
				}
				if shortParent && (calls.Load() > 3 || time.Since(started) > 2*time.Second || ctx.Err() != context.DeadlineExceeded) {
					t.Fatalf("search outlived its deadline: elapsed=%v calls=%d err=%v", time.Since(started), calls.Load(), ctx.Err())
				}
			})
		}
	}
}

func TestRuTorKeepsRecentListingWhenOlderListingFails(t *testing.T) {
	a := NewRuTor()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search/0/11/010/2/"):
			return response(`<div id="index"><table><tr><td><a href="/torrent/27/book">Ночная история</a></td></tr></table></div>`), nil
		case strings.HasPrefix(r.URL.Path, "/search/0/11/010/1/"):
			return nil, errors.New("old listing unavailable")
		case r.URL.Path == "/torrent/27/book":
			return response(`<div>Тип: Аудиокнига<br>Язык: русский</div>`), nil
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			return response(""), nil
		}
	})
	rows, _, err := a.Search(t.Context(), "audiobook", "", []string{"Ann"})
	if err == nil || len(rows) != 1 || rows[0].ID != "27" {
		t.Fatalf("rows %v, error %v", rows, err)
	}
}

func TestRuTorRepeatWithUnavailableCardPreservesReader(t *testing.T) {
	db, err := store.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	library := search.New(db)
	tracker := NewRuTor()
	const title = "Книга (Аудиокнига) [RUS]"
	const reader = "Марина Ракитина"
	cardAvailable := false
	tracker.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			return response(`<div id="index"><table><tr><td><a href="/torrent/27/book">` + title + `</a></td></tr></table></div>`), nil
		}
		if r.URL.Path != "/torrent/27/book" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if !cardAvailable {
			return nil, errors.New("card unavailable")
		}
		return response(`<div id="details">Чтец: ` + reader + `<br>Автор: Н. Автор<br>Продолжительность: 03:10</div>`), nil
	})
	find := func(readers []string) search.Result {
		t.Helper()
		r, err := library.Find(t.Context(), "rutor", tracker, "audiobook", "Книга", readers, "all")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A new release with sufficient evidence in the listing can still be shown.
	first := find(nil)
	if !first.Failed || len(first.Items) != 1 || first.Items[0].Cached {
		t.Fatalf("new listing: %+v", first)
	}
	cardAvailable = true
	complete := find([]string{reader})
	if complete.Failed || len(complete.Items) != 1 || complete.Items[0].Cached {
		t.Fatalf("complete card: %+v", complete)
	}
	cardAvailable = false
	retry := find([]string{reader})
	if !retry.Failed || len(retry.Items) != 1 || !retry.Items[0].Cached || retry.Items[0].Author != "Н. Автор" || retry.Items[0].Duration != "03:10" || !slices.Equal(retry.Items[0].Matched, []string{reader}) {
		t.Fatalf("after card failure: %+v", retry)
	}
	saved, err := db.Cached(t.Context(), "rutor", "audiobook", time.Now())
	if err != nil || len(saved) != 1 || !slices.Equal(saved[0].Readers, []string{reader}) {
		t.Fatalf("index after failure: %+v, %v", saved, err)
	}
}
