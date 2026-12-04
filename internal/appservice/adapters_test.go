package appservice

import (
	"context"
	"errors"
	"testing"

	"gitlab.com/kettary/media-search/internal/model"
)

type testSite struct {
	model.Adapter
	calls int
	fail  error
}

func (s *testSite) Search(context.Context, string, string, []string) ([]model.Item, []string, error) {
	s.calls++
	return []model.Item{{ID: "online"}}, nil, s.fail
}

func TestCatalogSelection(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		saved, fail                        bool
		wantSite, wantCatalog, wantRecords int
	}{
		{"guest without direct request", false, false, 0, 1, 1}, {"authenticated", true, false, 1, 0, 1}, {"partial with fallback", true, true, 1, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := new(testSite)
			if tc.fail {
				site.fail = errors.New("connection failed")
			}
			calls := 0
			a := withCatalog{site, func(context.Context, string, string, []string) ([]model.Item, []string, error) {
				calls++
				return []model.Item{{ID: "catalog"}}, nil, nil
			}, tc.saved}
			items, _, err := a.Search(t.Context(), "audiobook", "Гарри Поттер", nil)
			for _, item := range items {
				if (item.ID == "catalog") != (item.Details["origin"] == "catalog") {
					t.Fatalf("unexpected origin: %+v", item)
				}
			}
			if err != nil || len(items) != tc.wantRecords || calls != tc.wantCatalog || site.calls != tc.wantSite {
				t.Fatalf("items=%v err=%v direct=%d catalog=%d", items, err, site.calls, calls)
			}
		})
	}
}
