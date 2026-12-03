//go:build darwin && cgo

package session

import (
	"context"
	"os"
	"testing"
)

// Opt in because this test writes to the logged-in user's system keychain.
func TestMacKeychainRoundTrip(t *testing.T) {
	if os.Getenv("MEDIA_SEARCH_TEST_KEYCHAIN") != "1" {
		t.Skip("set MEDIA_SEARCH_TEST_KEYCHAIN=1 for the macOS keychain integration test")
	}
	dir := t.TempDir()
	first := New(dir, "")
	const id = "kinozal"
	first.login = func(context.Context, string) ([]savedCookie, error) {
		return []savedCookie{{Name: "fixture", Value: "test", Domain: "kinozal.me", Path: "/", Secure: true}}, nil
	}
	t.Cleanup(func() {
		if err := first.Logout(context.Background(), id); err != nil {
			t.Errorf("clean test keychain item: %v", err)
		}
	})
	if err := first.Login(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	second := New(dir, "")
	if saved, err := second.Status(t.Context(), id); err != nil || !saved {
		t.Fatalf("reopened profile: saved=%v, err=%v", saved, err)
	}
	if err := second.Logout(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if saved, err := New(dir, "").Status(t.Context(), id); err != nil || saved {
		t.Fatalf("after logout: saved=%v, err=%v", saved, err)
	}
}
