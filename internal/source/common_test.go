package source

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuTorMalformedPageIsUnavailable(t *testing.T) {
	a := NewRuTor()
	a.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(strings.Repeat("<div>", 600)), nil })
	_, _, e := a.Search(t.Context(), "audiobook", "книга", nil)
	if e == nil {
		t.Fatal("expected invalid markup to fail")
	}
}
func TestLocalRequestSizeAndRedirect(t *testing.T) {
	for _, tc := range []struct{ name, body, redirect string }{{"limit", "123456", ""}, {"magnet", "", "magnet:?xt=test"}, {"foreign redirect", "", "https://example.invalid/"}} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.redirect != "" {
					w.Header().Set("Location", tc.redirect)
					w.WriteHeader(302)
					return
				}
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			b, _, e := read(t.Context(), newClient(0), server.URL, 5)
			if len(b) != 0 || e == nil {
				t.Errorf("%q %v", b, e)
			}
		})
	}
}

func TestTrackerDownloadAuthResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body, location, mitigation string
		status                           int
		requiresLogin                    bool
	}{
		{name: "login form", body: " <form><input type=password></form>", status: 200, requiresLogin: true},
		{name: "unauthorized", status: 401, requiresLogin: true},
		{name: "login redirect", location: "/forum/login.php", status: 302, requiresLogin: true},
		{name: "foreign redirect", location: "https://example.test/forum/login.php", status: 302},
		{name: "forbidden", status: 403},
		{name: "unrelated HTML", body: "<h1>Out of quota</h1>", status: 200},
		{name: "challenge", status: 401, mitigation: "challenge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				res := response(tc.body)
				res.StatusCode = tc.status
				res.Header.Set("Location", tc.location)
				res.Header.Set("cf-mitigated", tc.mitigation)
				return res, nil
			})}
			for _, host := range []string{"rutracker.org", "nnmclub.to", "kinozal.me"} {
				_, err := forumDownload(t.Context(), scopedClient(client), "https://"+host+"/forum/download.php", host)
				var required LoginRequired
				if err == nil || errors.As(err, &required) != tc.requiresLogin {
					t.Fatalf("%s: wrong authentication status for %s: %v", host, tc.name, err)
				}
				if tc.mitigation != "" && err.Error() != "Сайт запросил проверку браузера. Откройте раздачу или поиск в обычном браузере." {
					t.Fatalf("%s: %v", host, err)
				}
			}
		})
	}
}
