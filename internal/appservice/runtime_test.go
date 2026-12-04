package appservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/store"
)

func TestProfileRoundTripAndExclusiveOpen(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	preferences, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	saved := preferences.Get()
	for i := range saved.Sources {
		saved.Sources[i].Enabled = saved.Sources[i].ID == "librivox"
	}
	if err := preferences.Save(saved); err != nil {
		t.Fatal(err)
	}
	old, err := store.OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Save(ctx, "librivox", "audiobook", []model.Item{{ID: "old", Title: "Старая книга"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		if _, err := Open(ctx, dir, t.TempDir(), ""); !errors.Is(err, errProfileBusy) {
			t.Fatalf("open with legacy owner: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// A passive reader such as a file indexer should not block the app.
	reader, err := os.Open(filepath.Join(dir, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	first, err := Open(ctx, dir, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	if !reflect.DeepEqual(first.Settings().Sources, saved.Sources) {
		t.Fatalf("lost previous settings: %+v", first.Settings())
	}
	if _, err := Open(ctx, dir, t.TempDir(), ""); !errors.Is(err, errProfileBusy) {
		t.Fatalf("concurrent open: %v", err)
	}
	saved.Sources[0].Enabled = false
	if err := first.SaveSettings(saved); err != nil {
		t.Fatal(err)
	}
	first.Close()
	next, err := Open(ctx, dir, t.TempDir(), "")
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	if !reflect.DeepEqual(next.Settings().Sources, saved.Sources) {
		t.Fatal("changed settings lost on reopen")
	}
	next.Close()
	old, err = store.OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	records, err := old.Cached(ctx, "librivox", "audiobook", time.Now())
	if err != nil || len(records) != 1 || records[0].ID != "old" {
		t.Fatalf("legacy index after new app: records=%v err=%v", records, err)
	}
}

func TestOpenFailureReleasesProfile(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "preferences.json")
	if err := os.WriteFile(corrupt, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), dir, t.TempDir(), ""); err == nil {
		t.Fatal("opened corrupt profile")
	}
	f, err := lockProfile(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, err := os.ReadFile(corrupt)
	if err != nil || string(b) != "{" {
		t.Fatal("changed corrupt preferences")
	}
}
