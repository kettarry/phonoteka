package appservice

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"gitlab.com/kettary/media-search/internal/store"
)

// Set PHONOTEKA_LEGACY_CLI to the pre-lock macOS CLI to exercise migration
// and rollback. All disk writes target the test's disposable profile.
func TestLegacyCLICoexistence(t *testing.T) {
	legacy := os.Getenv("PHONOTEKA_LEGACY_CLI")
	if runtime.GOOS != "darwin" || legacy == "" {
		t.Skip("requires pre-lock macOS CLI in PHONOTEKA_LEGACY_CLI")
	}
	dir := t.TempDir()
	preferences, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	saved := preferences.Get()
	for i := range saved.Sources {
		saved.Sources[i].Enabled = false
	}
	if err := preferences.Save(saved); err != nil {
		t.Fatal(err)
	}

	base, stop := startLegacyCLI(t, legacy, dir)
	readLegacy := func(base string) store.Settings {
		t.Helper()
		client := http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get(base + "/api/settings")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result store.Settings
		if resp.StatusCode != 200 {
			t.Fatalf("legacy settings HTTP %d", resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := readLegacy(base); len(got.Sources) != len(saved.Sources) {
		t.Fatal("old CLI did not load profile")
	}
	if s, err := Open(t.Context(), dir, t.TempDir(), ""); !errors.Is(err, errProfileBusy) {
		if s != nil {
			s.Close()
		}
		t.Fatalf("new app failed to detect active legacy CLI: %v", err)
	}
	stop()

	s, err := Open(t.Context(), dir, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	// Legacy startup cannot see the shared lock. Both processes are tested
	// using a profile with all network sources and the updater disabled.
	base, stop = startLegacyCLI(t, legacy, dir)
	if got := readLegacy(base); got.Sources[0].Enabled {
		t.Fatal("unexpected legacy preferences")
	}
	saved.Sources[0].Enabled = true
	if err := s.SaveSettings(saved); err != nil {
		t.Fatal(err)
	}
	if got := readLegacy(base); got.Sources[0].Enabled {
		t.Fatal("expected old process to retain stale settings")
	}
	stop()
	s.Close()

	base, stop = startLegacyCLI(t, legacy, dir)
	defer stop()
	if got := readLegacy(base); !got.Sources[0].Enabled {
		t.Fatal("legacy rollback lost settings written by new app")
	}
}

func startLegacyCLI(t *testing.T, exe, dir string) (string, func()) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), exe, "--data-dir", dir, "--port", "0", "--no-browser")
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = cmd.Process.Signal(os.Interrupt)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stop)
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(output)
		if scanner.Scan() {
			ready <- scanner.Text()
		} else {
			ready <- ""
		}
		_, _ = io.Copy(io.Discard, output)
	}()
	select {
	case line := <-ready:
		_, url, ok := strings.Cut(line, "http://127.0.0.1:")
		if !ok {
			t.Fatal("old CLI did not announce loopback address")
		}
		return "http://127.0.0.1:" + strings.TrimSpace(url), stop
	case <-time.After(10 * time.Second):
		t.Fatal("old CLI startup timed out")
	}
	return "", stop
}
