package source

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func keeperRowHTML(group, id, title, seeds string) string {
	return fmt.Sprintf(`<tr><td class="cat"><img src="/pic/cat/2.gif"></td><td><a href="/group/%s/torrent/%s">%s</a><a class="ext" href="https://kinozal.me/details.php?id=%s">на трекере</a></td><td>1.56 ГБ</td><td>%s</td><td>0 пиров</td><td>2 хранителя</td></tr>`, group, id, title, id, seeds)
}

func keeperPageHTML(term, rows, next string) string {
	empty := ""
	if rows == "" {
		empty = "Ничего не найдено"
	}
	return `<form><input name="s" value="` + term + `"></form><div><table class="torrent-list">` + rows + `</table>` + empty + next + `</div>`
}

const keeperBook = "Джоан Роулинг - Гарри Поттер и философский камень / Фэнтези / 2000 / Александр Клюквин, Юрий Заборовский / MP3"

func TestKeepersTitleSearch(t *testing.T) {
	var calls int
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		group := strings.Split(r.URL.Path, "/")[2]
		term := r.URL.Query().Get("s")
		if r.Method != "GET" || r.URL.Host != "save.kinozal.me" || (group != "3806" && group != "3866") || r.URL.Path != "/group/"+group+"/torrents" || r.Header.Get("Cookie") != "" || term != "философский" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		good := keeperRowHTML(group, "127", keeperBook, "2<br>сида")
		partial := keeperRowHTML(group, "333", strings.Replace(keeperBook, "Гарри", "Тайна", 1), "2<br>сида")
		deleted := `<tr><td class="del" colspan="2">Удалена</td></tr>`
		foreign := keeperRowHTML(group, "600", keeperBook+" / [RUS/ENG]", "4 сида")
		return response(keeperPageHTML(term, good+partial+deleted+foreign, "")), nil
	})}
	items, notes, err := searchKeepers(t.Context(), client, "Поттер камень и философский Гарри", nil)
	if err != nil || len(items) != 1 || len(notes) != 0 || calls != 2 {
		t.Fatalf("items=%+v notes=%v err=%v calls=%d", items, notes, err, calls)
	}
	i := items[0]
	if i.ID != "127" || i.Title != "Гарри Поттер и философский камень" || i.Author != "Джоан Роулинг" || strings.Join(i.Readers, ",") != "Александр Клюквин,Юрий Заборовский" || !i.ListingOnly || i.Details["language_unverified"] != true || i.PageURL != "https://kinozal.me/details.php?id=127" || i.Torrent != "" || i.Seeds == nil || *i.Seeds != 2 || i.Size == nil || i.Observed != nil {
		t.Fatalf("incorrect recording %+v", i)
	}
}

func TestKeepersLanguageStatusAndIdentity(t *testing.T) {
	const group = "3806"
	for _, tc := range []struct {
		name, extra, seeds string
		want, unknown      bool
	}{
		{"explicit Russian", " / Язык озвучки: русский", "2 сида", true, false},
		{"foreign language", " / Украинский", "2 сида", false, false},
		{"tag", " / [RUS]", "2 сида", true, false},
		{"explicit unknown", " / Язык озвучки: не указан", "2 сида", true, true},
		{"unknown", "", "8&nbsp;дней без&nbsp;сида", true, true},
		{"foreign tag", " / ENG", "2 сида", false, false},
		{"contradictory", " / [RUS] / Язык озвучки: английский", "2 сида", false, false},
		{"unregistered", "", "не зарегистрирована", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := parseHTML(keeperPageHTML("поттер", keeperRowHTML(group, "273531", keeperBook+tc.extra, tc.seeds), ""))
			items, more, err := keeperPage(doc, "/group/3806/torrents", "поттер", 0)
			if err != nil || more || (len(items) == 1) != tc.want {
				t.Fatalf("items=%+v more=%v err=%v", items, more, err)
			}
			if tc.want && (items[0].Details["language_unverified"] == true) != tc.unknown {
				t.Fatalf("wrong language metadata %+v", items)
			}
			if tc.name == "unknown" && items[0].Seeds != nil {
				t.Fatal("absence duration parsed as seeds")
			}
		})
	}
}

func TestKeepersReaderSearch(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		group := strings.Split(r.URL.Path, "/")[2]
		term := r.URL.Query().Get("s")
		good := keeperRowHTML(group, "1", keeperBook, "1 сид")
		asAuthor := keeperRowHTML(group, "2", "Александр Клюквин - Биография / Классика / 2000 / Юрий Иванов / MP3", "1 сид")
		return response(keeperPageHTML(term, good+asAuthor, "")), nil
	})}
	items, _, err := searchKeepers(t.Context(), client, "", []string{"Клюквин Александр"})
	if len(items) != 1 || items[0].ID != "1" || err != nil {
		t.Fatalf("items=%+v err=%v", items, err)
	}
}

func TestKeepersDistinguishesFailedAndEmptySearch(t *testing.T) {
	const path = "/group/3806/torrents"
	const word = "поттер"
	good := keeperRowHTML("3806", "273531", keeperBook, "1 сид")
	for _, body := range []string{"<title>Verification</title>", keeperPageHTML("другое", "", ""), strings.Replace(keeperPageHTML(word, "", ""), "Ничего не найдено", "", 1), keeperPageHTML(word, strings.Replace(good, "details.php?id=273531", "details.php?id=42", 1), "")} {
		if _, _, err := keeperPage(parseHTML(body), path, word, 0); err == nil {
			t.Fatal("unrecognized search treated as successful")
		}
	}
	if items, more, err := keeperPage(parseHTML(keeperPageHTML(word, "", "")), path, word, 0); len(items) != 0 || more || err != nil {
		t.Fatalf("genuine empty response: %v %v %v", items, more, err)
	}
}

func TestKeepersBoundedPaginationAndPartialFailure(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if strings.Contains(r.URL.Path, "3866") {
			resp := response("")
			resp.StatusCode = 503
			return resp, nil
		}
		term := r.URL.Query().Get("s")
		page := 1
		if r.URL.Query().Get("page") == "1" {
			page = 2
		}
		good := keeperRowHTML("3806", fmt.Sprint(page), keeperBook, "1 сид")
		next := fmt.Sprintf(`<a class="fa fa-chevron-right" href="%s?s=%s&amp;o=5&amp;page=%d"></a>`, r.URL.Path, url.QueryEscape(term), page)
		return response(keeperPageHTML(term, good, next)), nil
	})}
	items, notes, err := searchKeepers(t.Context(), client, "поттер", nil)
	if calls != 3 || len(items) != 2 || len(notes) != 1 || err == nil {
		t.Fatalf("calls=%d items=%+v notes=%v err=%v", calls, items, notes, err)
	}
}

func TestKinozalTopicCover(t *testing.T) {
	a := NewKinozal(nil)
	var requests int
	a.public.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Host != "save.kinozal.me" || r.Header.Get("Cookie") != "" || r.Method != "GET" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		const image = "https://kinozal.me/i/poster/1/9/1404919.jpg"
		switch r.URL.Path {
		case "/group/3866/torrent/1404919":
			return response(`<div class="torrent-poster"><a href="https://kinozal.me/details.php?id=999"><img src="` + image + `"></a></div>`), nil
		case "/group/3806/torrent/1404919":
			return response(`<img src="/pic/cat/2.gif"><div class="torrent-poster"><a href="https://kinozal.me/details.php?id=1404919"><img src="` + image + `"></a></div>`), nil
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	})
	for _, invalid := range []string{"", "../1404919", "42?a=1"} {
		if got := a.TopicCover(t.Context(), invalid); got != "" || requests != 0 {
			t.Fatal(invalid, got, requests)
		}
	}
	if got := a.TopicCover(t.Context(), "1404919"); got != "https://kinozal.me/i/poster/1/9/1404919.jpg" || requests != 2 {
		t.Fatal(got, requests)
	}
}
