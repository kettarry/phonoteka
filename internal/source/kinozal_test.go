package source

import (
	"golang.org/x/text/encoding/charmap"
	"net/http"
	"strings"
	"testing"
)

func TestKinozalRecording(t *testing.T) {
	for _, tc := range []struct {
		lang string
		want int
	}{{"Русский", 1}, {"Английский", 0}, {"", 1}} {
		c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/browse.php":
				term, _ := charmap.Windows1251.NewDecoder().String(r.URL.Query().Get("s"))
				if r.URL.Query().Get("c") != "2" || term != "Сибиряк" {
					t.Error("wrong query")
				}
				if r.URL.Query().Get("g") != "1" {
					return response("Найдено 0 раздач"), nil
				}
				return response(`<table><tr><td class=bt><img onclick="cat(2)"></td><td class=nam><a href="/details.php?id=2151100">Две книги</a></td><td>12</td><td>4.08 ГБ</td><td class=sl_s>0</td></tr></table>`), nil
			case "/details.php":
				return response(`<img class="p200" src="/i/poster/1/2/book.jpg"><div class="bx1 justify lbls"><h2>Автор: Автор<br>Озвучивает: <a>Сибиряк</a></h2></div><div id=tabs>Продолжительность: 75:37:32<br>Язык: ` + tc.lang + `</div><div id=cem>Язык: Русский</div>`), nil
			case "/download.php":
				if r.URL.Query().Get("id") != "2151100" {
					t.Error("wrong release")
				}
				return response("<html>login</html>"), nil
			}
			t.Fatalf("unexpected URL %s", r.URL.Path)
			return nil, nil
		})}
		a := NewKinozal(c)
		items, _, err := a.Search(t.Context(), "audiobook", "", []string{"Сибиряк"})
		if err != nil || len(items) != tc.want {
			t.Fatal(items, err)
		}
		if len(items) > 0 {
			it := items[0]
			if it.CoverURL != "https://kinozal.me/i/poster/1/2/book.jpg" {
				t.Fatal(it.CoverURL)
			}
			if it.ID != "2151100" || len(it.Readers) != 1 || it.Readers[0] != "Сибиряк" || it.Size == nil || it.Seeds == nil || *it.Seeds != 0 {
				t.Fatal(it)
			}
			if tc.lang == "" {
				if it.Details["language_unverified"] != true || it.Torrent != "" {
					t.Fatal(it)
				}
				continue
			}
			if _, err = a.Download(t.Context(), it.Torrent); err == nil || !strings.Contains(err.Error(), "вход") {
				t.Fatal(err)
			}
		}
	}
}
