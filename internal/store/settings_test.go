package store

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestFreshPreferencesAndRestart(t *testing.T) {
	dir := t.TempDir()
	prefs, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := prefs.Get()
	wantIDs := []string{"librivox", "rutracker", "kinozal", "rutor", "nnmclub"}
	var ids []string
	for _, source := range s.Sources {
		ids = append(ids, source.ID)
		if !source.Enabled {
			t.Fatalf("disabled: %s", source.ID)
		}
	}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("sources %v", ids)
	}
	s.Sources[2].Enabled = false
	s.Sources[2].Name = "untrusted label"
	slices.Reverse(s.Sources)
	if err := prefs.Save(s); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Get()
	if got.Sources[2] != (Source{ID: "kinozal", Name: "Kinozal", Enabled: false}) {
		t.Fatalf("saved source: %+v", got.Sources[2])
	}
	public, err := json.Marshal(got.Public())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(public, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["sources"] == nil || fields["session_sources"] == nil {
		t.Fatal("unexpected public fields", string(public))
	}
	path := filepath.Join(dir, "preferences.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("settings file is not private")
	}
}

func TestSourceRequiresBooleanEnabled(t *testing.T) {
	for _, raw := range []string{`{"id":"kinozal"}`, `{"id":"kinozal","enabled":null}`, `{"id":"kinozal","enabled":"false"}`} {
		var source Source
		if err := json.Unmarshal([]byte(raw), &source); err == nil {
			t.Fatalf("accepted invalid source: %s", raw)
		}
	}
}

func TestInvalidSettingsLeaveSavedProfileIntact(t *testing.T) {
	dir := t.TempDir()
	prefs, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	good := prefs.Get()
	if err := prefs.Save(good); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "preferences.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Settings){
		func(s *Settings) { s.Sources = s.Sources[1:] },
		func(s *Settings) { s.Sources[0].ID = s.Sources[1].ID },
		func(s *Settings) { s.Sources[0].ID = "unknown" },
		func(s *Settings) { s.Sources = append(s.Sources, Source{ID: "additional"}) },
	} {
		bad := prefs.Get()
		change(&bad)
		if err := prefs.Save(bad); err == nil {
			t.Fatal("accepted invalid catalog")
		}
		disk, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(disk, original) || !reflect.DeepEqual(prefs.Get(), good) {
			t.Fatal("invalid update changed settings")
		}
	}
}
