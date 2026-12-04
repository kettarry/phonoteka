package session

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/torrent"
)

// Exercise the actual login helper pipe, cookie persistence, session transport
// and each tracker adapter against an isolated TLS site. No system vault or
// network tracker is used.
func TestSignedInTrackerDownloads(t *testing.T) {
	for _, tc := range []struct {
		id, host, filePath, query string
		create                    func(*http.Client) model.Adapter
	}{
		{"kinozal", "kinozal.me", "/download.php", "id=21", func(c *http.Client) model.Adapter { return source.NewKinozal(c) }},
		{"rutracker", "rutracker.org", "/forum/dl.php", "t=21", func(c *http.Client) model.Adapter { return source.NewRuTracker(c) }},
		{"nnmclub", "nnmclub.to", "/forum/download.php", "id=21", func(c *http.Client) model.Adapter { return source.NewNNMClubWithClient(c) }},
	} {
		t.Run(tc.id, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			helper := filepath.Join(dir, "login")
			script := "#!/bin/sh\n[ \"$1\" = " + tc.id + " ] || exit 1\nprintf '%s' '[{\"name\":\"account\",\"value\":\"fixture-only\",\"domain\":\"" + tc.host + "\",\"path\":\"/\",\"secure\":true},{\"name\":\"theme\",\"value\":\"dark\",\"domain\":\"" + tc.host + "\",\"path\":\"/\"}]'\n"
			if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			v := profilesVault{}
			m := New(dir, helper)
			m.vault = v
			if err := m.Login(ctx, tc.id); err != nil {
				t.Fatal(err)
			}
			// New app process reads the existing profile binding from Keychain.
			m = New(dir, helper)
			m.vault = v
			var expired atomic.Bool
			valid := "d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:01234567890123456789ee"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != tc.filePath || r.URL.RawQuery != tc.query {
					http.NotFound(w, r)
					return
				}
				account, err := r.Cookie("account")
				if err != nil || account.Value != "fixture-only" || expired.Load() {
					// A persistent display-preference cookie still exists after
					// the site invalidates the account.
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/x-bittorrent")
				_, _ = io.WriteString(w, valid)
			}))
			defer server.Close()
			target, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			local := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != tc.host {
					return nil, errors.New("unexpected origin")
				}
				local := r.Clone(r.Context())
				local.URL.Host = target.Host
				return server.Client().Transport.RoundTrip(local)
			})
			c, err := m.Client(ctx, tc.id, &http.Client{Transport: local})
			if err != nil {
				t.Fatal(err)
			}
			a := tc.create(c)
			download := func() {
				t.Helper()
				b, err := a.Download(ctx, "21")
				if err != nil || string(b) != valid || torrent.Validate(b) != nil {
					t.Fatalf("download: %v, %d bytes", err, len(b))
				}
			}
			download()
			expired.Store(true)
			generation := m.Generation(tc.id)
			_, err = a.Download(ctx, "21")
			var login source.LoginRequired
			if !errors.As(err, &login) {
				t.Fatalf("missing explicit login response: %v", err)
			}
			if err := m.Invalidate(tc.id, generation); err != nil {
				t.Fatal(err)
			}
			if ok, err := m.Status(ctx, tc.id); ok || err != nil {
				t.Fatal("expired server login remained connected", err)
			}
			if err := m.Login(ctx, tc.id); err != nil {
				t.Fatal(err)
			}
			if err := m.Invalidate(tc.id, generation); err != nil {
				t.Fatal(err)
			}
			expired.Store(false)
			download()
		})
	}
}

func TestVerificationCookiesNeverRepresentAnAccount(t *testing.T) {
	for _, authenticated := range []bool{false, true} {
		dir := t.TempDir()
		m := New(dir, "/unused")
		account := m.trackers["rutracker"].account
		const stale = `{"name":"cf_clearance","value":"fixture","domain":".rutracker.org","path":"/"}`
		legacy := "[" + stale + "]"
		if authenticated {
			legacy = "[" + stale + `,{"name":"account","value":"fixture","domain":"rutracker.org","path":"/"}]`
		}
		v := profilesVault{account: []byte(legacy)}
		m.vault = v
		if active, err := m.Status(t.Context(), "rutracker"); err != nil || active != authenticated {
			t.Fatalf("wrong legacy status: %v, %v", active, err)
		}
		c, err := m.Client(t.Context(), "rutracker", &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			want := ""
			if authenticated {
				want = "account=fixture"
			}
			if r.Header.Get("Cookie") != want {
				t.Fatal("unrelated cookies attached to request")
			}
			h := make(http.Header)
			for _, name := range []string{"__cf_bm", "cf_clearance", "_cfuvid", "cf_chl_test", "_ga", "_gid", "_ga_example", "_ym_test"} {
				h.Add("Set-Cookie", name+"=fixture; Path=/; Secure")
			}
			return &http.Response{StatusCode: 200, Header: h, Body: http.NoBody, Request: r}, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			resp, err := c.Get("https://rutracker.org/forum/")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		}
	}
}
