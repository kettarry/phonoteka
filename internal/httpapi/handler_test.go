package httpapi

import (
	"context"
	"encoding/json"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const meta = "d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:01234567890123456789ee"

type fixture struct{ payload string }

func (*fixture) Supports(k string) bool { return k == "audiobook" }
func (*fixture) Search(context.Context, string, string, []string) ([]model.Item, []string, error) {
	return []model.Item{{ID: "42", Title: "Книга", Torrent: "hidden-token"}}, nil, nil
}
func (f *fixture) Download(_ context.Context, s string) ([]byte, error) {
	if s != "hidden-token" {
		panic("wrong recording")
	}
	return []byte(f.payload), nil
}
func TestLocalAPI(t *testing.T) {
	dir := t.TempDir()
	p, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := store.OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	f := &fixture{meta}
	app := New("8768", p, search.New(idx), func(context.Context, string) (model.Adapter, error) { return f, nil }, nil)
	call := func(method, path, body, host, origin, mark string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("X-Media-Search", mark)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	host := "127.0.0.1:8768"
	for _, tc := range []struct{ host, origin, mark string }{{"elsewhere.test", "", "1"}, {host, "https://other.invalid", "1"}, {host, "", ""}} {
		if got := call("POST", "/api/search", "{}", tc.host, tc.origin, tc.mark).Code; got != 403 {
			t.Fatalf("guard %d", got)
		}
	}
	if call("GET", "/", "", "other.invalid", "", "").Code != 403 {
		t.Fatal("host")
	}
	if res := call("GET", "/", "", host, "", ""); res.Code != 200 || !strings.Contains(res.Body.String(), "Фонотека") {
		t.Fatal("assets")
	}
	for _, id := range []string{"rutracker", "kinozal", store.DirectNNM} {
		r := call("POST", "/api/search", `{"source":"`+id+`","query":"Книга"}`, host, "", "1")
		var got search.Result
		if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil || len(got.Items) != 1 || got.Items[0].Download == "" || strings.Contains(r.Body.String(), "hidden-token") {
			t.Fatal(r.Body.String())
		}
		body := `{"id":"` + got.Items[0].Download + `"}`
		f.payload = meta
		w := call("POST", "/api/download", body, host, "", "1")
		if w.Code != http.StatusOK || w.Body.String() != meta || w.Header().Get("Content-Disposition") == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		f.payload = "d4:infodee"
		if call("POST", "/api/download", body, host, "", "1").Code != 422 {
			t.Fatal("invalid torrent")
		}
	}
}
