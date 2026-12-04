package source

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kettarry/phonoteka/internal/model"
)

const ruList = `<table id="tor-tbl"><tbody><tr><td>1</td><td>+</td><td class="f-name-col"><div class="f-name"><a href="viewforum.php?f=402">Аудиокниги</a></div></td><td class="t-title-col"><div class="t-title"><a class="tLink" href="viewtopic.php?t=341">Одна книга</a></div></td><td class="u-name-col">Имя загрузившего</td><td class="tor-size" data-ts_text="1920"><a class="tr-dl" href="dl.php?t=341">Скачать</a></td><td><b>0</b></td><td>5</td></tr></tbody></table>`
const ruPost = `<div class="post_body"><var class="postImg postImgAligned img-right" title="//i74.fastpic.ru/big/2015/cover.jpg"></var>Автор: Лев Толстой<br>Исполнитель: Пётр Иванов, Иван Петров<br>Язык: английский<br>Язык озвучки: русский<br>Продолжительность: 03:12:26</div><div class="post_body">Язык озвучки: английский</div>`

func TestRuTrackerSearchDownload(t *testing.T) {
	c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "rutracker.org" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Host)
		}
		switch r.URL.Path {
		case "/forum/tracker.php":
			if r.URL.Query().Get("nm") != "Пётр%Иванов" || !slices.Contains(strings.Split(r.URL.Query().Get("f"), ","), "402") {
				t.Error("wrong params")
			}
			return response(ruList), nil
		case "/forum/viewtopic.php":
			if r.URL.Query().Get("t") != "341" {
				t.Error("wrong card")
			}
			return response(ruPost), nil
		case "/forum/dl.php":
			if r.URL.Query().Get("t") != "341" {
				t.Error("wrong file")
			}
			return response("metadata"), nil
		default:
			return nil, fmt.Errorf("unknown path")
		}
	})}
	a := NewRuTracker(c)
	rows, notes, e := a.Search(t.Context(), "audiobook", "", []string{"Пётр Иванов"})
	if e != nil || len(rows) != 1 || len(notes) != 1 {
		t.Fatalf("%+v %v %v", rows, notes, e)
	}
	it := rows[0]
	if it.CoverURL != "https://i74.fastpic.ru/big/2015/cover.jpg" {
		t.Fatal(it.CoverURL)
	}
	if it.ID != "341" || it.Author != "Лев Толстой" || !slices.Equal(it.Readers, []string{"Пётр Иванов", "Иван Петров"}) || it.Size == nil || *it.Size != 1920 || it.Seeds == nil || *it.Seeds != 0 || it.Duration != "03:12:26" {
		t.Fatalf("%+v", it)
	}
	b, e := a.Download(t.Context(), it.Torrent)
	if string(b) != "metadata" || e != nil {
		t.Fatalf("download: %q, %v", b, e)
	}
}

func TestRuTrackerAccessAndScope(t *testing.T) {
	for _, tc := range []struct {
		name, list, card string
		items            int
		failed           bool
		hasTorrent       bool
		knownSeeds       bool
	}{
		{"zero", `<table id="tor-tbl"><tr><td>Ничего не найдено</td></tr></table>`, "", 0, false, false, false},
		{"session", `<form><input type="password"></form>`, "", 0, true, false, false},
		{"broken markup", "changed", "", 0, true, false, false},
		{"changed listing", `<table id="tor-tbl"><tr><td>changed</td></tr></table>`, "", 0, true, false, false},
		{"foreign kind", strings.Replace(ruList, "f=402", "f=7", 1), ruPost, 0, false, false, false},
		{"foreign language", ruList, strings.Replace(ruPost, "озвучки: русский", "озвучки: немецкий", 1), 0, false, false, false},
		{"unknown language", ruList, `<div class="post_body">Книга</div><div class="post_body">Язык: русский</div>`, 1, false, false, true},
		{"foreign link", strings.Replace(ruList, `href="dl.php`, `href="https://elsewhere.invalid/forum/dl.php`, 1), ruPost, 1, false, false, true},
		{"other edition file", strings.Replace(ruList, "dl.php?t=341", "dl.php?t=342", 1), ruPost, 1, false, false, true},
		{"missing seeds", strings.Replace(ruList, "<b>0</b>", "<b>1</b> дн.", 1), ruPost, 1, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewRuTracker(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/forum/viewtopic.php" {
					return response(tc.card), nil
				}
				return response(tc.list), nil
			})})
			items, _, e := a.Search(t.Context(), "audiobook", "книга", nil)
			if (e != nil) != tc.failed || len(items) != tc.items {
				t.Fatalf("items=%+v err=%v", items, e)
			}
			if tc.name == "unknown language" && items[0].Details["language_unverified"] != true {
				t.Fatal(items)
			}
			if len(items) == 1 && ((items[0].Torrent != "") != tc.hasTorrent || (items[0].Seeds != nil) != tc.knownSeeds) {
				t.Fatalf("%+v", items[0])
			}
		})
	}
}

func TestRuTrackerRedirectRequiresLogin(t *testing.T) {
	a := NewRuTracker(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := response("")
		resp.StatusCode = 302
		resp.Header.Set("Location", "/forum/login.php?return=private")
		return resp, nil
	})})
	_, _, err := a.Search(t.Context(), "audiobook", "книга", nil)
	if err == nil || !strings.Contains(err.Error(), "вход") || strings.Contains(err.Error(), "private") {
		t.Fatalf("public failure: %v", err)
	}
}

func TestRuTrackerCatalogTopicCover(t *testing.T) {
	const id = "9000000000000001"
	card := ruPost
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != "https://rutracker.org/forum/viewtopic.php?t="+id || r.Method != http.MethodGet {
			t.Fatal(r.URL, r.Method)
		}
		return response(card), nil
	})}
	site := NewRuTracker(client)
	if got := site.TopicCover(t.Context(), id); got != "https://i74.fastpic.ru/big/2015/cover.jpg" {
		t.Fatal(got)
	}
	card = "<div class=post_body>Нет изображения</div>" + ruPost
	if got := site.TopicCover(t.Context(), id); got != "" {
		t.Fatal("Картинка из ответа в теме:", got)
	}
	if got := site.TopicCover(t.Context(), "1&start=20"); got != "" || requests != 2 {
		t.Fatal(got, requests)
	}
}

func TestRuTrackerArchivedPoster(t *testing.T) {
	const id = "6938702"
	const want = "https://i129.fastpic.org/big/2026/1116/cf/684aea35ab7f3ab183ae3e507058c7cf.jpg"
	path := filepath.Join(t.TempDir(), "books.sqlite")
	if _, err := ImportRuTrackerCatalog(t.Context(), path, strings.NewReader(catalogRow("490", 6938702, "Роулинг - Кубок Огня [Семён Ващенко, 2026, MP3]"))); err != nil {
		t.Fatal(err)
	}
	books, _, err := NewRuTrackerCatalog(path).Search(t.Context(), "audiobook", "Кубок Огня", nil)
	if err != nil || len(books) != 1 || books[0].CoverURL != want {
		t.Fatalf("искали обложку в каталоге: %+v, %v", books, err)
	}
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		res := response("Access denied")
		res.StatusCode = http.StatusForbidden
		return res, nil
	})}
	tracker := NewRuTracker(client)
	if got := tracker.TopicCover(t.Context(), id); got != want || calls != 1 {
		t.Fatal("ссылка для старого избранного при HTTP 403:", got, calls)
	}
	if got := tracker.TopicCover(t.Context(), id+"0"); got != "" {
		t.Fatal("обложка другого издания:", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := tracker.TopicCover(ctx, id); got != "" || calls != 2 {
		t.Fatal("отмена запроса:", got, calls)
	}
}

func TestBundledRuTrackerCoverIndex(t *testing.T) {
	rows := ruTrackerCoverRows()
	if len(rows) == 0 {
		t.Fatal("пустой индекс обложек")
	}
	var previous string
	for _, row := range rows {
		id, raw, ok := strings.Cut(row, "\t")
		if !ok || !topicNumber.MatchString(id) || id <= previous || raw == "" || raw != model.PublicCoverURL("rutracker", raw) {
			t.Fatalf("неверный адрес или порядок темы %q после %q", id, previous)
		}
		previous = id
	}
}
