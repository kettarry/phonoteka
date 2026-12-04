package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/torrent"
)

func TestFixturePartialSaveAndExpiry(t *testing.T) {
	input, commands := io.Pipe()
	events, output := io.Pipe()
	exited := make(chan error, 1)
	go func() { exited <- serve(input, output, true); output.Close() }()
	scanner := bufio.NewScanner(events)
	next := func(want string) map[string]any {
		t.Helper()
		if !scanner.Scan() {
			t.Fatal("missing", want)
		}
		var e map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil || e["type"] != want || e["v"] != float64(1) {
			t.Fatalf("%s: %v", want, e)
		}
		return e
	}
	send := func(r map[string]any) {
		t.Helper()
		r["v"] = 1
		if err := json.NewEncoder(commands).Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { commands.Close(); events.Close() })
	next("ready")
	send(map[string]any{"op": "search", "id": "one", "query": "Детство"})
	result := next("results")
	row := result["items"].([]any)[0].(map[string]any)
	dir := t.TempDir()
	path := filepath.Join(dir, "book.torrent")
	send(map[string]any{"op": "save", "id": "file", "item": row["id"], "path": path})
	if e := next("done"); e["id"] != "file" {
		t.Fatal(e)
	}
	b, err := os.ReadFile(path)
	if err != nil || torrent.Validate(b) != nil {
		t.Fatal("invalid fixture download", err)
	}
	send(map[string]any{"op": "cancel", "id": "one"})
	next("error")
	send(map[string]any{"op": "search", "id": "two", "query": "Детство"})
	next("results")
	send(map[string]any{"op": "save", "id": "stale", "item": row["id"], "path": path})
	if e := next("error"); e["id"] != "stale" {
		t.Fatal(e)
	}
	commands.Close()
	// Drain terminal events while the server cancels its pending fixture.
	for scanner.Scan() {
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("helper survived EOF")
	}
}

func TestAtomicSaveRetainsExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "book.zip")
	if err := os.WriteFile(path, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		err := atomicSave(ctx, path, func(w *os.File) error {
			if _, err := io.WriteString(w, "partial"); err != nil {
				return err
			}
			if cancelled {
				cancel()
				return nil
			}
			return errors.New("transfer failed")
		})
		cancel()
		b, readErr := os.ReadFile(path)
		files, dirErr := os.ReadDir(dir)
		if err == nil || string(b) != "prior" || readErr != nil || dirErr != nil || len(files) != 1 {
			t.Fatalf("save error %v, result %s, files %v", err, b, files)
		}
	}
}

func TestProtocolRejectsVersionAndOversizedInput(t *testing.T) {
	var out strings.Builder
	if err := serve(strings.NewReader("{\"v\":2,\"id\":\"old\",\"op\":\"search\",\"query\":\"abc\"}\n"), &out, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"type":"error"`) {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := serve(strings.NewReader(strings.Repeat("x", 70000)), &out, true); err == nil {
		t.Fatal("accepted oversized input")
	}
}

func TestOversizedSourceResultLeavesConnectionUsable(t *testing.T) {
	var out strings.Builder
	h := helper{out: json.NewEncoder(&out), searchID: "demo", downloads: make(map[string]download)}
	item := model.Item{Title: strings.Repeat("<", 400000), Direct: "https://archive.org/book.zip"}
	if err := h.results(t.Context(), "demo", "source", []model.Item{item}); err == nil {
		t.Fatal("oversized source result accepted")
	}
	if len(h.downloads) != 0 || out.Len() != 0 {
		t.Fatal("unpublished download or oversized frame")
	}
	h.emit(event{Type: "ready"})
	if !strings.Contains(out.String(), `"type":"ready"`) {
		t.Fatal("connection not usable")
	}
}
