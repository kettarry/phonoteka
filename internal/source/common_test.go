package source

import (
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

func TestChallengeIsNotAnEmptyResultOrAPasswordError(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		res := response("<html>challenge</html>")
		res.StatusCode = http.StatusForbidden
		res.Header.Set("cf-mitigated", "challenge")
		return res, nil
	})}
	_, _, err := read(t.Context(), client, "https://example.test/", 512)
	if err == nil || !strings.Contains(err.Error(), "Cloudflare") {
		t.Fatal(err)
	}
}
