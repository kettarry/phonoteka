package session

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type memoryVault struct{ data []byte }

func (v *memoryVault) read(string) ([]byte, error)       { return slices.Clone(v.data), nil }
func (v *memoryVault) write(_ string, data []byte) error { v.data = slices.Clone(data); return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSessionIsolationAndRenewal(t *testing.T) {
	ctx := t.Context()
	const id = "kinozal"
	vault := &memoryVault{}
	m := New(t.TempDir(), "/unused")
	m.vault = vault
	m.login = func(context.Context, string) ([]savedCookie, error) {
		return []savedCookie{
			{Name: "auth", Value: "first", Path: "/books", Domain: "kinozal.me", Secure: true},
			{Name: "unrelated", Value: "private", Path: "/", Domain: "not-kinozal.example"},
			{Name: "expired", Value: "stale", Path: "/", Domain: "kinozal.me", Expires: time.Now().Add(-time.Hour).Unix()},
		}, nil
	}
	if err := m.Login(ctx, id); err != nil {
		t.Fatal(err)
	}
	var requests int
	var cookies string
	var redirect bool
	base := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		cookies = r.Header.Get("Cookie")
		h := make(http.Header)
		code := 200
		if redirect {
			code = 302
			h.Set("Location", "https://unrelated.example/file")
		} else if r.URL.Path == "/books/rotate" {
			h.Add("Set-Cookie", "auth=second; Secure; Path=/books")
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	c, err := m.Client(ctx, id, base)
	if err != nil {
		t.Fatal(err)
	}
	get := func(url string) {
		t.Helper()
		resp, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	get("https://kinozal.me/books/rotate")
	if cookies != "auth=first" {
		t.Fatalf("cookies %q", cookies)
	}
	get("https://kinozal.me/books/42")
	if cookies != "auth=second" {
		t.Fatalf("rotation: %q", cookies)
	}
	get("https://kinozal.me/bookshelf")
	if cookies != "" {
		t.Fatal("path leaked")
	}
	before := requests
	for _, url := range []string{"http://kinozal.me/books", "https://foo.kinozal.me/books", "https://kinozal.me:44/books", "https://elsewhere.test/"} {
		if _, err := c.Get(url); err == nil {
			t.Fatal("untrusted request accepted")
		}
	}
	if requests != before {
		t.Fatal("untrusted request dispatched")
	}
	redirect = true
	_, err = c.Get("https://kinozal.me/books")
	if err == nil || requests != before+1 {
		t.Fatal("foreign redirect followed")
	}
	redirect = false
	m.login = func(context.Context, string) ([]savedCookie, error) { return nil, errors.New("fake-private-token") }
	if err := m.Login(ctx, id); err == nil || strings.Contains(err.Error(), "fake-private-token") {
		t.Fatal("cancel leaked error")
	}
	get("https://kinozal.me/books")
	if cookies != "auth=second" {
		t.Fatal("cancel lost session")
	}
	restarted := New(t.TempDir(), "/unused")
	restarted.vault = vault
	active, err := restarted.Status(ctx, id)
	if err != nil || !active {
		t.Fatalf("restart: %t %v", active, err)
	}
	if err := m.Logout(ctx, id); err != nil {
		t.Fatal(err)
	}
	get("https://kinozal.me/books")
	if cookies != "" {
		t.Fatal("logout did not revoke client")
	}
	active, err = m.Status(ctx, id)
	if active || err != nil || len(vault.data) != 0 {
		t.Fatal("logout did not clear storage")
	}
}

func TestLogoutCancelsPendingLogin(t *testing.T) {
	m := New(t.TempDir(), "/unused")
	m.vault = &memoryVault{}
	started := make(chan struct{})
	m.login = func(ctx context.Context, _ string) ([]savedCookie, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- m.Login(t.Context(), "rutracker") }()
	<-started
	if err := m.Logout(t.Context(), "rutracker"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancel lost")
		}
	case <-time.After(time.Second):
		t.Fatal("window still open")
	}
}

func TestObserverIgnoresExpiredSecretAndForeignSetCookie(t *testing.T) {
	m := New(t.TempDir(), "/unused")
	vault := &memoryVault{data: []byte(`[{"name":"old","value":"expired-secret","domain":"kinozal.me","path":"/","expires":1}]`)}
	m.vault = vault
	ctx := t.Context()
	if active, err := m.Status(ctx, "kinozal"); active || err != nil {
		t.Fatal(active, err)
	}
	m.login = func(context.Context, string) ([]savedCookie, error) {
		return []savedCookie{{Name: "auth", Value: "new", Domain: "kinozal.me", Path: "/"}}, nil
	}
	if err := m.Login(ctx, "kinozal"); err != nil {
		t.Fatal(err)
	}
	base := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Add("Set-Cookie", "auth=bad; Domain=unrelated.example; Path=/")
		h.Add("Set-Cookie", "auth=; Max-Age=0; Path=/")
		return &http.Response{StatusCode: 200, Header: h, Body: http.NoBody, Request: r}, nil
	})}
	c, err := m.Client(ctx, "kinozal", base)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get("https://kinozal.me/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if active, err := m.Status(ctx, "kinozal"); active || err != nil || len(vault.data) != 0 {
		t.Fatal("remote expiry left saved credentials")
	}
}

type profilesVault map[string][]byte

func (v profilesVault) read(account string) ([]byte, error) { return slices.Clone(v[account]), nil }
func (v profilesVault) write(account string, data []byte) error {
	v[account] = slices.Clone(data)
	return nil
}

func TestSeparateAccountsAndProfileDirectories(t *testing.T) {
	ctx := t.Context()
	shared := profilesVault{}
	dir := t.TempDir()
	from := New(dir, "/unused")
	from.vault = shared
	from.login = func(context.Context, string) ([]savedCookie, error) {
		return []savedCookie{{Name: "session", Value: "synthetic", Domain: "nnmclub.to", Path: "/forum"}}, nil
	}
	if err := from.Login(ctx, "nnmclub"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir, id string
		want    bool
	}{
		{dir, "nnmclub", true}, {dir, "kinozal", false}, {t.TempDir(), "nnmclub", false},
	} {
		restored := New(tc.dir, "/unused")
		restored.vault = shared
		active, err := restored.Status(ctx, tc.id)
		if err != nil || active != tc.want {
			t.Fatal("profile leaked or session not restored", active, err)
		}
	}
}

func TestGuestQueriesShareCookiesUntilLoginOrLogout(t *testing.T) {
	ctx := t.Context()
	m := New(t.TempDir(), "/unused")
	v := profilesVault{}
	m.vault = v
	m.login = func(context.Context, string) ([]savedCookie, error) {
		return []savedCookie{{Name: "account", Value: "known", Domain: "nnmclub.to", Path: "/forum"}}, nil
	}
	var sent string
	start := make(chan struct{})
	release := make(chan struct{})
	base := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		switch r.URL.Path {
		case "/forum/first":
			h.Add("Set-Cookie", "guest=fixture; Path=/forum; Secure")
			h.Add("Set-Cookie", "bad=wide; Domain=to; Path=/forum")
		case "/forum/slow":
			close(start)
			<-release
			h.Add("Set-Cookie", "late=stale; Path=/forum")
		default:
			sent = r.Header.Get("Cookie")
		}
		return &http.Response{StatusCode: 200, Header: h, Body: http.NoBody, Request: r}, nil
	})}
	const id = "nnmclub"
	client := func() *http.Client {
		t.Helper()
		c, err := m.Client(ctx, id, base)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	get := func(url string) {
		t.Helper()
		r, err := client().Get("https://nnmclub.to" + url)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	get("/forum/first")
	get("/forum/download.php")
	if sent != "guest=fixture" {
		t.Fatalf("guest download cookie: %q", sent)
	}
	if active, err := m.Status(ctx, id); err != nil || active || len(v) != 0 {
		t.Fatal("guest promoted into Keychain")
	}
	get("/other")
	if sent != "" {
		t.Fatal("guest cookie outside path")
	}
	slow := client()
	done := make(chan error, 1)
	go func() {
		r, err := slow.Get("https://nnmclub.to/forum/slow")
		if err == nil {
			r.Body.Close()
		}
		done <- err
	}()
	<-start
	if err := m.Login(ctx, id); err != nil {
		t.Fatal(err)
	}
	get("/forum/download.php")
	if sent != "account=known" {
		t.Fatal("guest mixed with login")
	}
	if err := m.Logout(ctx, id); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	get("/forum/download.php")
	if sent != "" {
		t.Fatalf("stale guest cookie after logout: %q", sent)
	}
}

func TestSessionErrorsHaveSafeDistinctPublicMessages(t *testing.T) {
	m := New(t.TempDir(), "/unused")
	m.vault = profilesVault{}
	m.login = func(context.Context, string) ([]savedCookie, error) { return nil, errors.New("private-test-value") }
	start := make(chan struct{})
	cancelled := make(chan error, 1)
	failures := []error{m.Login(t.Context(), "kinozal")}
	m.login = func(ctx context.Context, _ string) ([]savedCookie, error) {
		close(start)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go func() { cancelled <- m.Login(t.Context(), "kinozal") }()
	<-start
	failures = append(failures, m.Login(t.Context(), "kinozal"))
	if err := m.Logout(t.Context(), "kinozal"); err != nil {
		t.Fatal(err)
	}
	failures = append(failures, <-cancelled, errVault)
	seen := map[string]bool{}
	for _, err := range failures {
		var public interface{ PublicMessage() string }
		if !errors.As(err, &public) {
			t.Fatal("missing public message", err)
		}
		msg := public.PublicMessage()
		if msg == "" || strings.Contains(msg, "private-test-value") || seen[msg] {
			t.Fatal("unsafe or indistinguishable error", msg)
		}
		seen[msg] = true
	}
}

func TestLegacyHelperOpenedBrowserForAnyTracker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tracker-login")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m := New(dir, path)
	for _, id := range []string{"rutracker", "kinozal", "nnmclub"} {
		if err := m.Login(t.Context(), id); !errors.Is(err, errExternal) || strings.Contains(err.Error(), "Kinozal") {
			t.Fatal(id, err)
		}
	}
}
