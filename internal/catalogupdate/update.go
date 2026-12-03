package catalogupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gitlab.com/kettary/media-search/internal/source"
)

const Filename = "rutracker-books.sqlite"

type publisher interface {
	Latest(context.Context) (Release, error)
	Download(context.Context, Release, io.Writer) error
}

// ActivePath is resolved for each search so readers switch at the next query.
func ActivePath(ctx context.Context, profile, bundle string) string {
	local, packed := filepath.Join(profile, Filename), filepath.Join(bundle, Filename)
	if _, err := os.Stat(local); errors.Is(err, os.ErrNotExist) {
		return packed
	}
	if _, err := os.Stat(packed); err == nil && local != packed {
		localName, _, localErr := source.RuTrackerCatalogVersion(ctx, local)
		packedName, _, packedErr := source.RuTrackerCatalogVersion(ctx, packed)
		if localErr == nil && packedErr == nil && validReleaseName(localName) && packedName > localName {
			return packed
		}
	}
	return local
}

func Run(ctx context.Context, profile, bundle string, enabled func() bool) {
	p := NewPublisher()
	maintain(ctx, enabled, func(ctx context.Context) (string, error) { return refresh(ctx, p, profile, bundle) })
}

func maintain(ctx context.Context, enabled func() bool, check func(context.Context) (string, error)) {
	for ctx.Err() == nil {
		delay := time.Minute
		if enabled() {
			attempt, cancel := context.WithTimeout(ctx, 45*time.Minute)
			name, err := check(attempt)
			cancel()
			delay = 24 * time.Hour
			switch {
			case ctx.Err() != nil:
				return
			case errors.Is(err, syscall.EWOULDBLOCK):
				delay = time.Minute
			case err != nil:
				log.Printf("Каталог RuTracker: %v. Следующая попытка через час.", err)
				delay = time.Hour
			case name != "":
				log.Printf("Обновлён каталог RuTracker (%s).", name)
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// flock is released by the OS even when the process exits during a download.
// Keep the lock file in place: deleting it would let peers lock different inodes.
func lockIndex(output string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(output+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func refresh(ctx context.Context, p publisher, profile, bundle string) (string, error) {
	dest := filepath.Join(profile, Filename)
	lock, err := lockIndex(dest)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	stage, err := prepareStage(dest)
	if err != nil {
		return "", err
	}
	defer os.Remove(stage)
	next, err := p.Latest(ctx)
	if err != nil {
		return "", err
	}
	name, sha, err := source.RuTrackerCatalogVersion(ctx, ActivePath(ctx, profile, bundle))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Legacy or unreadable indexes are replaced only after a fully verified import.
	if err == nil && (name > next.Name || name == next.Name && sha == next.SHA256) {
		return "", nil
	}

	f, err := os.OpenFile(filepath.Join(stage, "download.7z"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	downloadErr := p.Download(ctx, next, f)
	closeErr := f.Close()
	if downloadErr != nil {
		return "", downloadErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if _, err = install(ctx, stage, f.Name(), dest, next.Name, next.SHA256); err != nil {
		return "", fmt.Errorf("импорт снимка: %w", err)
	}
	return next.Name, nil
}

// ImportLocal installs a user-supplied archive, including for offline distribution.
func ImportLocal(ctx context.Context, archive, output string) (int, error) {
	file, err := os.Open(archive)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if dest, err := os.Stat(output); err == nil && os.SameFile(info, dest) {
		return 0, errors.New("пути архива и индекса совпадают")
	}
	lock, err := lockIndex(output)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	// For a publisher-named archive record its actual digest so the first automatic check
	// can reuse this index. Unknown names can still be imported manually.
	name := filepath.Base(archive)
	digest := ""
	if validReleaseName(name) {
		hash := sha256.New()
		buf := make([]byte, 128<<10)
		for {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			n, err := file.Read(buf)
			hash.Write(buf[:n])
			if err == io.EOF {
				break
			}
			if err != nil {
				return 0, err
			}
		}
		digest = hex.EncodeToString(hash.Sum(nil))
	} else {
		name = ""
	}
	stage, err := prepareStage(output)
	if err != nil {
		return 0, err
	}
	defer os.Remove(stage)
	return install(ctx, stage, archive, output, name, digest)
}

// One private staging directory per output, on the same filesystem. Clean interrupted
// attempts under the index lock, including SQLite's rollback journal.
func prepareStage(output string) (string, error) {
	dir := filepath.Join(filepath.Dir(output), "."+filepath.Base(output)+".updating")
	if err := os.Mkdir(dir, 0700); err == nil {
		return dir, nil
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("не удалось открыть временную папку каталога")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "download.7z" || name == "ready.sqlite" || strings.HasPrefix(name, ".rutracker-") && (strings.HasSuffix(name, ".sqlite") || strings.HasSuffix(name, ".sqlite-journal")) {
			if !entry.IsDir() {
				if err := os.Remove(filepath.Join(dir, name)); err != nil {
					return "", err
				}
			}
		}
	}
	return dir, nil
}

func install(ctx context.Context, stage, archive, output, name, digest string) (int, error) {
	ready := filepath.Join(stage, "ready.sqlite")
	defer os.Remove(ready)
	n, err := source.ImportRuTrackerArchive(ctx, archive, ready, name, digest)
	if err != nil {
		return 0, err
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err = os.Rename(ready, output); err != nil {
		return 0, err
	}
	return n, nil
}
