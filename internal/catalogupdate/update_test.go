package catalogupdate

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"gitlab.com/kettary/media-search/internal/source"
)

type testPublisher struct {
	release   Release
	data      []byte
	before    func()
	fail      error
	downloads int
}

func (p *testPublisher) Latest(context.Context) (Release, error) { return p.release, nil }
func (p *testPublisher) Download(ctx context.Context, r Release, w io.Writer) error {
	p.downloads++
	if p.before != nil {
		p.before()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := w.Write(p.data); err != nil {
		return err
	}
	return p.fail
}
func bookArchive(t *testing.T, word string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	row := fmt.Sprintf("490;Аудиокниги;123;hash;%s [RUS];100;2010\n", word)
	if err := tw.WriteHeader(&tar.Header{Name: "category_33.csv", Mode: 0600, Size: int64(len(row))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, row); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestRefresh(t *testing.T) {
	ctx := t.Context()
	profile, bundle := t.TempDir(), t.TempDir()
	first := bookArchive(t, "Первая")
	old := filepath.Join(bundle, "csv_20260101.7z")
	if err := os.WriteFile(old, first, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportLocal(ctx, old, filepath.Join(bundle, Filename)); err != nil {
		t.Fatal(err)
	}
	p := &testPublisher{release: Release{Name: "csv_20260101.7z", SHA256: fmt.Sprintf("%x", sha256.Sum256(first))}, data: first}
	check := func(term string) {
		t.Helper()
		items, _, err := source.NewRuTrackerCatalog(ActivePath(ctx, profile, bundle)).Search(ctx, "audiobook", term, nil)
		if err != nil || len(items) != 1 {
			t.Fatalf("%s: %v, %v", term, items, err)
		}
	}
	if name, err := refresh(ctx, p, profile, bundle); err != nil || name != "" || p.downloads != 0 {
		t.Fatal(name, err, p.downloads)
	}
	p.release.Name = "csv_20260201.7z"
	p.data = bookArchive(t, "Вторая")
	p.release.SHA256 = fmt.Sprintf("%x", sha256.Sum256(p.data))
	p.before = func() {
		check("Первая")
		if _, err := refresh(ctx, p, profile, bundle); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatal("parallel update", err)
		}
	}
	p.fail = io.ErrUnexpectedEOF
	if _, err := refresh(ctx, p, profile, bundle); err == nil {
		t.Fatal("expected failure")
	}
	check("Первая")
	p.fail = nil
	if name, err := refresh(ctx, p, profile, bundle); err != nil || name != p.release.Name {
		t.Fatal(name, err)
	}
	check("Вторая")
	p.before = nil
	if name, err := refresh(ctx, p, profile, bundle); err != nil || name != "" || p.downloads != 2 {
		t.Fatal(name, err, p.downloads)
	}
	p.release.Name = "csv_20260101.7z"
	p.release.SHA256 = "older"
	if name, err := refresh(ctx, p, profile, bundle); err != nil || name != "" || p.downloads != 2 {
		t.Fatal(name, err, p.downloads)
	}
	p.release.Name = "csv_20260201.7z"
	p.release.SHA256 = "replacement"
	p.data = []byte("broken")
	if _, err := refresh(ctx, p, profile, bundle); err == nil {
		t.Fatal("bad archive accepted")
	}
	check("Вторая")
	version, digest, err := source.RuTrackerCatalogVersion(ctx, ActivePath(ctx, profile, bundle))
	if err != nil || version != p.release.Name || digest == p.release.SHA256 {
		t.Fatal(version, digest, err)
	}
	paths, err := filepath.Glob(filepath.Join(profile, ".rutracker-*"))
	if err != nil || len(paths) != 0 {
		t.Fatal("temp files", paths, err)
	}
}
func TestMaintain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var enabled atomic.Bool
		var times []time.Time
		go maintain(ctx, enabled.Load, func(context.Context) (string, error) {
			times = append(times, time.Now())
			if len(times) == 1 {
				return "", errors.New("offline")
			}
			if len(times) == 3 {
				cancel()
			}
			return "", nil
		})
		synctest.Wait()
		if len(times) != 0 {
			t.Fatal("disabled source queried")
		}
		enabled.Store(true)
		<-ctx.Done()
		synctest.Wait()
		if len(times) != 3 || times[1].Sub(times[0]) != time.Hour || times[2].Sub(times[1]) != 24*time.Hour {
			t.Fatal(times)
		}
	})
}
func TestRefreshMissingOrLegacyIndex(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			profile, bundle := t.TempDir(), t.TempDir()
			ctx := t.Context()
			if legacy {
				if _, err := source.ImportRuTrackerCatalog(ctx, filepath.Join(profile, Filename), strings.NewReader("490;Аудиокниги;1;hash;Старая;99;2010")); err != nil {
					t.Fatal(err)
				}
			}
			data := bookArchive(t, "Новая")
			p := &testPublisher{release: Release{Name: "csv_20260301.7z", SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, data: data}
			if name, err := refresh(ctx, p, profile, bundle); err != nil || name != p.release.Name {
				t.Fatal(name, err)
			}
			if name, err := refresh(ctx, p, profile, bundle); err != nil || name != "" || p.downloads != 1 {
				t.Fatal(name, err, p.downloads)
			}
		})
	}
}

func TestNewerBundleAndInterruptedUpdate(t *testing.T) {
	profile, bundle := t.TempDir(), t.TempDir()
	build := func(dir, version, word string) Release {
		data := bookArchive(t, word)
		archive := filepath.Join(t.TempDir(), version)
		if err := os.WriteFile(archive, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ImportLocal(t.Context(), archive, filepath.Join(dir, Filename)); err != nil {
			t.Fatal(err)
		}
		return Release{Name: version, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	build(profile, "csv_20260101.7z", "Старая")
	newer := build(bundle, "csv_20260201.7z", "Новая")
	if got := ActivePath(t.Context(), profile, bundle); got != filepath.Join(bundle, Filename) {
		t.Fatal(got)
	}
	stage := filepath.Join(profile, "."+Filename+".updating")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"download.7z", ".rutracker-123.sqlite", ".rutracker-123.sqlite-journal", "ready.sqlite"} {
		if err := os.WriteFile(filepath.Join(stage, name), []byte("interrupted"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := &testPublisher{release: newer}
	if name, err := refresh(t.Context(), p, profile, bundle); err != nil || name != "" || p.downloads != 0 {
		t.Fatal(name, err, p.downloads)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("leftover staging directory", err)
	}
}
