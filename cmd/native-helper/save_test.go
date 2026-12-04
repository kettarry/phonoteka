package main

import (
	"bytes"
	"context"
	"errors"
	"gitlab.com/kettary/media-search/internal/source"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mediaResponse struct{ body []byte }

func (r mediaResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, ContentLength: -1, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(r.body))}, nil
}

func TestTruncatedAudioKeepsOriginal(t *testing.T) {
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	for _, tc := range []struct{ ext, body string }{
		{".zip", "PK\x03\x04truncated local header"},
		{".m4b", "\x00\x00\x00\x10ftypM4B \x00\x00\x00\x00\x00\x00\x00\xffmdatcut short"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			http.DefaultTransport = mediaResponse{[]byte(tc.body)}
			dir := t.TempDir()
			path := filepath.Join(dir, "book"+tc.ext)
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			h := helper{library: source.NewLibriVox()}
			err := atomicSave(t.Context(), path, func(w *os.File) error {
				return h.copyFile(t.Context(), download{address: "https://archive.org/book" + tc.ext, ext: tc.ext}, w)
			})
			verifyUnchanged(t, dir, path, err, "existing")
		})
	}
}

func verifyUnchanged(t *testing.T, dir, path string, err error, want string) {
	t.Helper()
	data, readErr := os.ReadFile(path)
	files, dirErr := os.ReadDir(dir)
	if err == nil || readErr != nil || dirErr != nil || string(data) != want || len(files) != 1 {
		t.Fatalf("save error %v, contents %q, files %v", err, data, files)
	}
}

func TestAtomicSaveDetectsDestinationChanges(t *testing.T) {
	for _, tc := range []string{"appeared", "modified", "replaced", "mtime"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "book")
			if tc != "appeared" {
				if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := atomicSave(context.Background(), path, func(w *os.File) error {
				if _, err := io.WriteString(w, "download"); err != nil {
					return err
				}
				switch tc {
				case "replaced":
					newPath := filepath.Join(dir, "another")
					if err := os.WriteFile(newPath, []byte("updated"), 0600); err != nil {
						return err
					}
					return os.Rename(newPath, path)
				case "mtime":
					if err := os.WriteFile(path, []byte("updated"), 0600); err != nil {
						return err
					}
					return os.Chtimes(path, time.Unix(1234, 0), time.Unix(1234, 0))
				default:
					return os.WriteFile(path, []byte("created or edited"), 0600)
				}
			})
			want := "created or edited"
			if tc == "replaced" || tc == "mtime" {
				want = "updated"
			}
			verifyUnchanged(t, dir, path, err, want)
		})
	}
}

func TestPublishNewRecording(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recording")
	if err := atomicSave(t.Context(), path, func(w *os.File) error { _, err := io.WriteString(w, "complete"); return err }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "complete" {
		t.Fatal(string(data), err)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestExclusiveCopyPreservesNamesOnFailure(t *testing.T) {
	for _, scenario := range []string{"success", "exists", "cancel", "read failure", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "book")
			if scenario == "exists" {
				if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := true
			src := readFunc(func(p []byte) (int, error) {
				if first {
					first = false
					return copy(p, "data"), nil
				}
				switch scenario {
				case "cancel":
					cancel()
					return 0, io.EOF
				case "replacement":
					replacement := filepath.Join(dir, "replacement")
					if err := os.WriteFile(replacement, []byte("other"), 0600); err != nil {
						return 0, err
					}
					if err := os.Rename(replacement, path); err != nil {
						return 0, err
					}
					fallthrough
				case "read failure":
					return 0, io.ErrUnexpectedEOF
				default:
					return 0, io.EOF
				}
			})
			err := copyExclusive(ctx, src, path)
			data, readErr := os.ReadFile(path)
			switch scenario {
			case "success":
				if err != nil || readErr != nil || string(data) != "data" {
					t.Fatal(err, readErr, string(data))
				}
			case "exists":
				if !errors.Is(err, os.ErrExist) || string(data) != "existing" {
					t.Fatal(err, string(data))
				}
			case "replacement":
				if err == nil || string(data) != "other" {
					t.Fatal(err, string(data))
				}
			default:
				if !errors.Is(err, errPartialCopy) || readErr != nil || len(data) != 0 || !strings.Contains(err.Error(), "неполная копия") {
					t.Fatalf("want empty file and actionable message: %v, %v, bytes %d", err, readErr, len(data))
				}
				e := operationError(ctx, request{Op: "save", ID: "test"}, download{}, err)
				if e.Type != "error" || !strings.Contains(e.Message, "неполная копия") ||
					scenario == "cancel" && !strings.Contains(e.Message, "отменено") {
					t.Fatalf("recovery guidance was lost in IPC: %+v", e)
				}
			}
		})
	}
}
