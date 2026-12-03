package httpapi

import (
	"context"
	"errors"
	"testing"
)

func TestBrowserOpensOnlyTrackerPages(t *testing.T) {
	var opened string
	app := &Handler{port: "8768", openBrowser: func(_ context.Context, page string) (string, error) {
		opened = page
		return "в Google Chrome", nil
	}}
	for _, tc := range []struct{ action, source, id, want string }{
		{"login", "rutracker", "", "https://rutracker.org/forum/login.php"},
		{"login", "kinozal", "", "https://kinozal.me/login.php"},
		{"login", "nnmclub", "", "https://nnmclub.to/forum/login.php"},
		{"release", "nnmclub", "333", "https://nnmclub.to/forum/viewtopic.php?t=333"},
		{"release", "rutor", "26764", "https://rutor.info/torrent/26764"},
		{"login", "rutor", "", ""},
		{"release", "kinozal", "2&token=secret", ""},
		{"release", "kinozal", "", ""},
		{"release", "external", "3", ""},
		{"open", "rutracker", "3", ""},
		{"login", "rutracker", "3", ""},
	} {
		opened = ""
		response := trackerPost(t, app, "/api/browser", map[string]string{
			"source": tc.source, "action": tc.action, "id": tc.id,
		})
		wantCode := 200
		if tc.want == "" {
			wantCode = 400
		}
		if response.Code != wantCode || opened != tc.want {
			t.Errorf("%+v: status %d, opened %q", tc, response.Code, opened)
		}
	}
	for _, tc := range []struct {
		page string
		code int
	}{
		{"https://rutor.is/torrent/42/one", 200},
		{"https://rutor.is/torrent/42/%D0%BA%D0%BD%D0%B8%D0%B3%D0%B0", 200},
		{"https://rutor.info/torrent/42/another", 200},
		{"https://rutor.is/torrent/4242/one", 400},
		{"https://rutor.is/torrent/42/..?secret=1", 400},
		{"https://rutor.is/torrent/42/%2e%2e", 400},
		{"https://rutor.is/torrent/42/a%2Fb", 400},
		{"https://fake.invalid/torrent/42/one", 400},
		{"https://user@rutor.is/torrent/42/one", 400},
	} {
		opened = ""
		r := trackerPost(t, app, "/api/browser", map[string]string{
			"source": "rutor", "action": "release", "id": "42", "page": tc.page,
		})
		if r.Code != tc.code || (tc.code == 200 && opened != tc.page) || (tc.code == 400 && opened != "") {
			t.Errorf("release %q: status %d, opened %q", tc.page, r.Code, opened)
		}
	}
	app.openBrowser = func(context.Context, string) (string, error) { return "", errors.New("launch failed") }
	r := trackerPost(t, app, "/api/browser", map[string]string{"source": "kinozal", "action": "login"})
	if r.Code != 503 {
		t.Errorf("browser launch failure: %d", r.Code)
	}
}
