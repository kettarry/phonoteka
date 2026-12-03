package catalogupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func httpResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}
}

func exampleRelease() Release {
	sum := sha256.Sum256([]byte("csv"))
	return Release{Name: "csv_20261128.7z", SHA256: hex.EncodeToString(sum[:]), Size: 3, URL: "https://downloader.disk.yandex.ru/archive?token=do-not-log"}
}

func TestPublisherLatest(t *testing.T) {
	r := exampleRelease()
	archive := func(name string) string {
		return fmt.Sprintf(`{"name":%q,"type":"file","sha256":%q,"size":%d,"file":%q}`, name, r.SHA256, r.Size, r.URL)
	}
	p := NewPublisher()
	calls := 0
	p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.URL.Host != "cloud-api.yandex.net" || req.URL.Query().Get("public_key") != publicFolder {
			t.Fatal(req.URL.Host)
		}
		switch req.URL.Query().Get("offset") {
		case "0":
			return httpResponse(200, `{"_embedded":{"offset":0,"total":4,"items":[`+archive("csv_20261031.7z")+","+archive("csv_20261131.7z")+`]}}`), nil
		case "2":
			return httpResponse(200, `{"_embedded":{"offset":2,"total":4,"items":[`+archive("csv_20261128.7z")+`,{"name":"csv_20261201.7z","type":"dir"}]}}`), nil
		default:
			t.Fatal("unexpected page")
		}
		return nil, nil
	})
	got, err := p.Latest(t.Context())
	if err != nil || got != r || calls != 2 {
		t.Fatalf("name=%s calls=%d err=%v", got.Name, calls, err)
	}
}

func TestPublisherRejectsInvalidLatest(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"missing page", `{}`},
		{"unexpected offset", `{"_embedded":{"offset":2,"total":2,"items":[]}}`},
		{"stalled pagination", `{"_embedded":{"offset":0,"total":1,"items":[]}}`},
		{"empty folder", `{"_embedded":{"offset":0,"total":0,"items":[]}}`},
		{"missing digest", `{"_embedded":{"offset":0,"total":1,"items":[{"name":"csv_20261128.7z","type":"file","size":90,"file":"https://downloader.disk.yandex.ru/archive"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPublisher()
			p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(200, tc.body), nil })
			if _, err := p.Latest(t.Context()); err == nil {
				t.Fatal("expected invalid metadata")
			}
		})
	}
}

func TestPublisherDownload(t *testing.T) {
	r := exampleRelease()
	for _, tc := range []struct {
		name, body string
		length     int64
		wantOK     bool
	}{
		{"good", "csv", 3, true}, {"chunked good", "csv", -1, true}, {"oversize", "csvx", -1, false}, {"truncated", "cs", -1, false}, {"wrong hash", "cst", 3, false}, {"wrong declared length", "csv", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPublisher()
			var requests int
			p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Host == "downloader.disk.yandex.ru" {
					res := httpResponse(302, "")
					res.Header.Set("Location", "https://mds.storage.yandex.net/object")
					return res, nil
				}
				if req.URL.Host != "mds.storage.yandex.net" || req.Header.Get("Referer") != "" {
					t.Fatal("unexpected request destination or referer")
				}
				res := httpResponse(200, tc.body)
				res.ContentLength = tc.length
				return res, nil
			})
			var out bytes.Buffer
			err := p.Download(t.Context(), r, &out)
			if (err == nil) != tc.wantOK || requests != 2 || (tc.wantOK && out.String() != "csv") {
				t.Fatalf("requests=%d err=%v", requests, err)
			}
		})
	}
}

func TestPublisherRejectsSignedLinkErrors(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		calls          int
	}{
		{"foreign redirect", "https://third-party.invalid/secret", 1},
		{"foreign initial", "https://downloader.disk.yandex.ru.example/secret", 0},
		{"userinfo", "https://name@downloader.disk.yandex.ru/archive", 0},
		{"plain http", "http://downloader.disk.yandex.ru/archive", 0},
		{"foreign port", "https://mds.storage.yandex.net:8443/archive", 0},
		{"invalid scheme escape", "https://downloader.disk.yandex.ru/%", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPublisher()
			calls := 0
			p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				res := httpResponse(302, "")
				res.Header.Set("Location", tc.location)
				return res, nil
			})
			r := exampleRelease()
			if tc.calls == 0 {
				r.URL = tc.location + "?auth=do-not-log"
			}
			err := p.Download(t.Context(), r, io.Discard)
			if err == nil || strings.Contains(err.Error(), "do-not-log") || calls != tc.calls {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	p := NewPublisher()
	p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) { return nil, fmt.Errorf("private URL %s", req.URL) })
	err := p.Download(t.Context(), exampleRelease(), io.Discard)
	if err == nil || strings.Contains(err.Error(), "do-not-log") {
		t.Fatal("transport error leaked URL")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.Download(ctx, exampleRelease(), io.Discard); err != context.Canceled {
		t.Fatal(err)
	}
}
