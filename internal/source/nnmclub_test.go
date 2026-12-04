package source

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

const nnmForm = `<form method="post" action="tracker.php"><input type="text" name="nm"><select name="f[]" multiple><option value="735">Аудиокниги</option></select><select name="o"><option value="10" selected>Дата</option></select><input name="ta" type="hidden" value="0"></form>`
const nnmHits = `Результатов поиска: 1 (max: 50)<table><tr><td>1</td><td><a href="tracker.php?f=735">Фантастика, Фэнтези (аудиокниги)</a></td><td><a href="viewtopic.php?t=1902748">Через речку, через лес</a></td><td>Автор раздачи</td><td><a href="download.php?id=1441222">DL</a></td><td>25,5 MB</td><td class="seedmed" title="Seeders">0</td><td>2</td><td>0</td><td>дата</td></tr></table>`

func TestNNMClubSearchAndDownload(t *testing.T) {
	a := NewNNMClub()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "nnmclub.to" {
			t.Errorf("foreign host %s", r.URL.Host)
		}
		switch r.URL.Path {
		case "/forum/tracker.php":
			if r.Method == http.MethodGet {
				return response(nnmForm), nil
			}
			if r.Method != http.MethodPost {
				t.Errorf("method %s", r.Method)
			}
			b, _ := io.ReadAll(r.Body)
			params, _ := url.ParseQuery(string(b))
			term, _ := charmap.Windows1251.NewDecoder().String(params.Get("nm"))
			if term != "Марина Ракитина" || !slices.Contains(params["f[]"], "735") || params.Get("ta") != "0" || params.Get("o") != "10" {
				t.Error("form parameters mismatch")
			}
			return response(nnmHits), nil
		case "/forum/viewtopic.php":
			if r.URL.Query().Get("t") != "1902748" {
				t.Error("wrong topic ID")
			}
			s := `<div class="postbody"><var class="postImg postImgAligned img-right" title="https://nnmstatic.win/forum/image.php?link=https://i2.imageban.ru/out/2026/cover.jpg"></var>Автор: Клиффорд Саймак<br>Читает: Марина Ракитина<br>Продолжительность: 01:09:05<br>Язык озвучки: русский</div><div class="postbody">Язык озвучки: английский</div>`
			encoded, _ := charmap.Windows1251.NewEncoder().String(s)
			res := response(encoded)
			res.Header.Set("Content-Type", "text/html; charset=windows-1251")
			return res, nil
		case "/forum/download.php":
			if r.URL.Query().Get("id") != "1441222" {
				t.Error("wrong attachment ID")
			}
			return response("metadata"), nil
		default:
			return nil, fmt.Errorf("unknown path")
		}
	})
	rows, notes, e := a.Search(t.Context(), "audiobook", "", []string{"Марина Ракитина"})
	if e != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v notes=%v err=%v", rows, notes, e)
	}
	it := rows[0]
	if it.CoverURL != "https://nnmstatic.win/forum/image.php?link="+url.QueryEscape("https://i2.imageban.ru/out/2026/cover.jpg") {
		t.Fatal(it.CoverURL)
	}
	if it.ID != "1902748" || it.Author != "Клиффорд Саймак" || !slices.Equal(it.Readers, []string{"Марина Ракитина"}) || it.Duration != "01:09:05" || it.Seeds == nil || *it.Seeds != 0 || it.Observed == nil || it.Size == nil || *it.Size != 26738688 {
		t.Fatalf("%+v", it)
	}
	b, e := a.Download(t.Context(), it.Torrent)
	if string(b) != "metadata" || e != nil {
		t.Fatalf("download: %q, %v", b, e)
	}
}
func TestNNMClubRecordingLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, lang string
		want       int
	}{{"unknown", "", 1}, {"foreign", "<br>Язык озвучки: английский", 0}, {"russian", "<br>Язык: русский", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewNNMClub()
			a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/forum/viewtopic.php" {
					return response(`<div class="postbody">Автор: Марина Ракитина<br>Читает: Иван Смирнов` + tc.lang + `</div>`), nil
				}
				if r.Method == "POST" {
					return response(nnmHits), nil
				}
				return response(nnmForm), nil
			})
			rows, _, e := a.Search(t.Context(), "audiobook", "Через речку", nil)
			if e != nil || len(rows) != tc.want {
				t.Fatalf("%v %v", rows, e)
			}
			if tc.name == "unknown" && (rows[0].Details["language_unverified"] != true || rows[0].Torrent != "") {
				t.Fatalf("unlabelled recording %+v", rows[0])
			}
			if len(rows) > 0 && slices.Contains(rows[0].Readers, "Марина Ракитина") {
				t.Error("author treated as reader")
			}
		})
	}
}
func TestNNMClubFailureAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		body   string
		failed bool
	}{{"Результатов поиска: 0 (max: 50)", false}, {"<html>unknown</html>", true}, {`<form action="login.php"><input type="password"></form>`, true}, {strings.Replace(nnmHits, "viewtopic.php?t=1902748", "https://elsewhere.invalid/forum/viewtopic.php?t=1902748", 1), true}} {
		a := NewNNMClub()
		a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == "POST" {
				return response(tc.body), nil
			}
			return response(nnmForm), nil
		})
		rows, _, e := a.Search(t.Context(), "audiobook", "книга", nil)
		if len(rows) != 0 || (e != nil) != tc.failed {
			t.Errorf("%v %v", rows, e)
		}
	}
}

func TestNNMClubCardSessionFailure(t *testing.T) {
	a := NewNNMClub()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/forum/viewtopic.php" {
			return response(`<form action="login.php"><input type="password"/></form>`), nil
		}
		if r.Method == "POST" {
			return response(nnmHits), nil
		}
		return response(nnmForm), nil
	})
	rows, _, e := a.Search(t.Context(), "audiobook", "книга", nil)
	if len(rows) > 0 || e == nil || !strings.Contains(e.Error(), "вход") {
		t.Errorf("rows %v, error %v", rows, e)
	}
}

func TestNNMClubDownloadFailureAndRetry(t *testing.T) {
	a := NewNNMClub()
	calls := 0
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return response(`<form action="login.php"><input type="password"/></form>`), nil
		}
		return response("metadata"), nil
	})
	if _, e := a.Download(t.Context(), "1441222"); e == nil || !strings.Contains(e.Error(), "вход") {
		t.Fatalf("login response: %v", e)
	}
	if _, e := a.Download(t.Context(), "other.invalid/link"); e == nil {
		t.Fatal("accepted non-numeric token")
	}
	b, e := a.Download(t.Context(), "1441222")
	if string(b) != "metadata" || e != nil || calls != 2 {
		t.Fatalf("%q %v calls=%d", b, e, calls)
	}
}

func TestNNMClubFollowsActualNextLink(t *testing.T) {
	var next, cards int
	var mu sync.Mutex
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/forum/viewtopic.php":
			mu.Lock()
			cards++
			mu.Unlock()
			return response(`<div class="postbody">Язык: русский</div>`), nil
		case r.Method == "POST":
			return response(nnmHits + `<a href="tracker.php?search_id=42&amp;start=50#pagestart">След.</a>`), nil
		case r.URL.Query().Get("start") == "50":
			if r.Method != "GET" || r.URL.Query().Get("search_id") != "42" || r.URL.Fragment != "" {
				t.Error("wrong continuation")
			}
			next++
			return response(strings.ReplaceAll(nnmHits, "1902748", "1902749")), nil
		default:
			return response(nnmForm), nil
		}
	})}
	a := NewNNMClubWithClient(client)
	rows, _, e := a.Search(t.Context(), "audiobook", "книга", nil)
	if e != nil || len(rows) != 2 || next != 1 || cards != 2 {
		t.Fatalf("rows %v, err %v, next %d, cards %d", rows, e, next, cards)
	}
}

func TestNNMClubGuestSearchControls(t *testing.T) {
	const controls = `<input type="hidden" name="prev_shf" value="1">
 <input type="radio" name="s" value="1"><input type="radio" name="s" value="2" checked>
 <input type="checkbox" name="shf" value="1" checked><input type="checkbox" name="sha" value="1" checked>
 <input type="checkbox" name="shc" value="1"><input type="checkbox" name="shr" checked disabled>
 <input type="submit" name="submit" value="Поиск">`
	a := NewNNMClub()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			b, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(b))
			submit, _ := charmap.Windows1251.NewDecoder().String(form.Get("submit"))
			if !slices.Equal(form["s"], []string{"2"}) || form.Get("shf") != "1" || form.Get("sha") != "1" || form.Has("shc") || form.Has("shr") || submit != "Поиск" {
				// The guest tracker hides the forum and uploader columns when their boxes are absent.
				return response(strings.Replace(strings.Replace(nnmHits, `<td><a href="tracker.php?f=735">Фантастика, Фэнтези (аудиокниги)</a></td>`, "", 1), `<td>Автор раздачи</td>`, "", 1)), nil
			}
			return response(nnmHits), nil
		}
		if r.URL.Path == "/forum/viewtopic.php" {
			return response(`<div class="postbody">Язык: русский<br>Читает: Марина Ракитина</div>`), nil
		}
		return response(strings.Replace(nnmForm, "</form>", controls+"</form>", 1)), nil
	})
	rows, notes, err := a.Search(t.Context(), "audiobook", "", []string{"Марина Ракитина"})
	if err != nil || len(rows) != 1 || rows[0].ID != "1902748" {
		t.Fatalf("rows %v notes %v error %v", rows, notes, err)
	}
}

func TestNNMClubGuestEmptyMarker(t *testing.T) {
	for _, tc := range []struct {
		name, markup string
		valid        bool
	}{
		{"observed result cell", `<table><tr><td class="row1" colspan="11">Не найдено</td></tr></table>`, true},
		{"unrelated page", `<p>Не найдено</p>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := nnmResults(parseHTML(tc.markup), nil)
			if len(rows) > 0 || (err == nil) != tc.valid {
				t.Errorf("%v, %v", rows, err)
			}
		})
	}
}

func TestNNMClubRetainsPageBeforeFailure(t *testing.T) {
	a := NewNNMClub()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Has("start") {
			return response("broken page"), nil
		}
		if r.Method == "POST" {
			return response(nnmHits + `<a href="tracker.php?start=50">След.</a>`), nil
		}
		return response(nnmForm), nil
	})
	rows, err := a.candidates(t.Context(), "название", false)
	if err == nil || len(rows) != 1 || rows[0].id != "1902748" {
		t.Fatalf("rows %v error %v", rows, err)
	}
}

func TestNNMClubTicket(t *testing.T) {
	const ticket = "https://bulk.nnmclub.to/download.php?id=1441222&uid=synthetic-user&csid=synthetic-ticket"
	for _, tc := range []struct {
		name, location string
		allowed        bool
	}{
		{"observed host and attachment", ticket, true},
		{"other host", strings.Replace(ticket, "bulk.nnmclub.to", "example.invalid", 1), false},
		{"other port", strings.Replace(ticket, "bulk.nnmclub.to", "bulk.nnmclub.to:8443", 1), false},
		{"other protocol", strings.Replace(ticket, "https", "http", 1), false},
		{"other file", strings.Replace(ticket, "id=1441222", "id=8", 1), false},
		{"multiple ids", ticket + "&id=8", false},
		{"unrecognised fields", ticket + "&other=synthetic", false},
		{"duplicate field", ticket + "&uid=synthetic", false},
		{"other path", strings.Replace(ticket, "/download.php", "/forum/download.php", 1), false},
		{"user info", strings.Replace(ticket, "//bulk", "//guest@bulk", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewNNMClub()
			forumCalls := 0
			bulkCalls := 0
			a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				forumCalls++
				if r.URL.Host != "nnmclub.to" {
					t.Error("forum client left its origin")
				}
				return syntheticRedirect(tc.location), nil
			})
			a.bulk.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				bulkCalls++
				if r.URL.String() != ticket || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Referer() != "" {
					t.Error("file request had unexpected address or headers")
				}
				return response("metadata"), nil
			})
			b, err := a.Download(t.Context(), "1441222")
			if forumCalls != 1 || (err == nil) != tc.allowed || (bulkCalls == 1) != tc.allowed || (string(b) == "metadata") != tc.allowed {
				t.Errorf("forum=%d file=%d valid=%t", forumCalls, bulkCalls, err == nil)
			}
			if err != nil && strings.Contains(err.Error(), "synthetic") {
				t.Error("error contains private ticket")
			}
		})
	}
}
func syntheticRedirect(location string) *http.Response {
	resp := response("")
	resp.StatusCode = http.StatusFound
	resp.Header.Set("Location", location)
	return resp
}
func TestNNMClubBulkRedirectStops(t *testing.T) {
	for _, tc := range []struct {
		destination string
		login       bool
	}{
		{"https://nnmclub.to/forum/login.php", true}, {"https://bulk.nnmclub.to/login.php", true}, {"https://elsewhere.invalid/file", false},
	} {
		a := NewNNMClub()
		calls := 0
		a.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return syntheticRedirect("https://bulk.nnmclub.to/download.php?id=7&uid=synthetic-user&csid=synthetic-ticket"), nil
		})
		a.bulk.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) { calls++; return syntheticRedirect(tc.destination), nil })
		_, err := a.Download(t.Context(), "7")
		if calls != 1 || err == nil || strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "вход") != tc.login {
			t.Errorf("calls=%d, error %v", calls, err)
		}
	}
}

func TestNNMClubHiddenAccountColumns(t *testing.T) {
	const prefs = `<input type="hidden" name="prev_shf" value="0">
 <input type="hidden" name="prev_sha" value="0">
 <input type="checkbox" name="shf" value="1"><input type="checkbox" name="sha" value="1">`
	a := NewNNMClub()
	a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return response(strings.Replace(nnmForm, "</form>", prefs+"</form>", 1)), nil
		}
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		if r.PostForm.Get("shf") != "1" || r.PostForm.Get("sha") != "1" {
			return response(`<table><tr><td>1</td><td><a href="viewtopic.php?t=1902748">Через речку, через лес</a></td><td><a href="download.php?id=1441222">DL</a></td><td>25 MB</td><td class=seedmed title=Seeders>1</td></tr></table>`), nil
		}
		return response(nnmHits), nil
	})
	rows, err := a.candidates(t.Context(), "Через речку, через лес", false)
	if err != nil || len(rows) != 1 || rows[0].id != "1902748" || rows[0].torrent != "1441222" {
		t.Fatalf("rows %v, error %v", rows, err)
	}
}

func TestNNMImageWrapperValidatesDestination(t *testing.T) {
	const card = nnmOrigin + "/forum/viewtopic.php?t=101586"
	const wrapper = "https://nnmstatic.win/forum/image.php?link="
	const target = "http://i.imgur.com/qQ1boNP.jpg"
	for _, tc := range []struct{ source, raw, want string }{
		{"nnmclub", wrapper + target, "https://i.imgur.com/qQ1boNP.jpg"},
		{"nnmclub", wrapper + "https://127.0.0.1/cover.jpg", ""},
		{"nnmclub", wrapper + url.QueryEscape(target+"?private=1"), ""},
		{"nnmclub", wrapper + target + "&link=" + target, ""},
		{"nnmclub", wrapper + target + "&token=secret", ""},
		{"nnmclub", "https://example.test/forum/image.php?link=" + target, ""},
		{"rutor", wrapper + target, ""},
	} {
		if got := coverURL(tc.source, card, tc.raw); got != tc.want {
			t.Errorf("coverURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestNNMClubKeepsFastpicCacheFromRelease(t *testing.T) {
	const markup = `<div class="postbody"><var class="postImg postImgAligned img-right" title="https://nnmstatic.win/forum/image.php?link=https://i4.fastpic.org/big/2010/1219/3c/65e094305a94bfd18c7036b6d247873c.jpg"></var></div>`
	const want = "https://nnmstatic.win/forum/image.php?link=https%3A%2F%2Fi4.fastpic.org%2Fbig%2F2010%2F1219%2F3c%2F65e094305a94bfd18c7036b6d247873c.jpg"
	if got := leadCover("nnmclub", nnmOrigin+"/forum/viewtopic.php?t=273014", parseHTML(markup)); got != want {
		t.Errorf("release cover = %q, want %q", got, want)
	}
}

func TestNNMClubFavoriteTopicCover(t *testing.T) {
	const page = "https://nnmclub.to/forum/viewtopic.php?t=273014"
	const original = "https://i4.fastpic.org/big/2010/1219/3c/65e094305a94bfd18c7036b6d247873c.jpg"
	const poster = `<div class="postbody"><var class="postImg" title="https://nnmstatic.win/forum/image.php?link=` + original + `"></var></div>`
	content := poster
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != page || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return response(content), nil
	})}
	site := NewNNMClubWithClient(client)
	if got, want := site.TopicCover(t.Context(), "273014"), "https://nnmstatic.win/forum/image.php?link="+url.QueryEscape(original); got != want {
		t.Errorf("cover = %q, want %q", got, want)
	}
	content = `<div class="postbody">Нет иллюстрации</div>` + poster
	if got := site.TopicCover(t.Context(), "273014"); got != "" {
		t.Errorf("accepted image from a reply: %q", got)
	}
	if got := site.TopicCover(t.Context(), "1&start=20"); got != "" || requests != 2 {
		t.Fatal(got, requests)
	}
}
