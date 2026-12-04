// Package appservice owns the local library used by the web and native transports.
package appservice

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"gitlab.com/kettary/media-search/internal/catalogupdate"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/session"
	"gitlab.com/kettary/media-search/internal/store"
)

func Open(ctx context.Context, profile, resources, loginHelper string) (*Service, error) {
	profile, err := filepath.Abs(profile)
	if err != nil {
		return nil, errors.New("Не удалось определить путь профиля Фонотеки.")
	}
	lock, err := lockProfile(ctx, profile)
	if err != nil {
		return nil, err
	}
	prefs, err := store.OpenPreferences(profile)
	if err != nil {
		lock.Close()
		return nil, errors.New("Не удалось открыть настройки. Проверьте каталог данных.")
	}
	index, err := store.OpenIndex(profile)
	if err != nil {
		lock.Close()
		return nil, errors.New("Не удалось открыть индекс аудиокниг.")
	}
	manager := session.New(profile, loginHelper)
	s := New(prefs, search.New(index), adapters(manager, profile, resources), manager)
	updateCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		catalogupdate.Run(updateCtx, profile, resources, func() bool { return s.enabled("rutracker") })
	}()
	s.close = func() {
		stop()
		<-done
		index.Close()
		lock.Close()
	}
	return s, nil
}

// Close waits for the updater before releasing the profile. Call after all
// foreground operations have returned.
func (s *Service) Close() {
	if s.close != nil {
		s.once.Do(s.close)
	}
}

var errProfileBusy = errors.New("Профиль Фонотеки уже открыт. Завершите другую Фонотеку и повторите запуск.")

func lockProfile(ctx context.Context, profile string) (*os.File, error) {
	if err := os.MkdirAll(profile, 0700); err != nil {
		return nil, errors.New("Не удалось открыть каталог профиля Фонотеки.")
	}
	// Never unlink the lock: each contender must acquire the same inode.
	f, err := os.OpenFile(filepath.Join(profile, ".fonoteka.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errors.New("Не удалось открыть блокировку профиля Фонотеки.")
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errProfileBusy
		}
		return nil, errors.New("Не удалось заблокировать профиль Фонотеки.")
	}
	if runtime.GOOS == "darwin" {
		if err := checkLegacy(ctx, filepath.Join(profile, "index.sqlite")); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

// A legacy CLI does not take our lock but keeps its SQLite connection open.
// The absolute file selector also works across old CLI ports, executable names
// and alternate spellings of the profile path.
func checkLegacy(ctx context.Context, index string) error {
	if _, err := os.Stat(index); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return errors.New("Не удалось проверить прежний индекс Фонотеки.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-Faf", "--", index)
	out, err := cmd.Output()
	if err == nil {
		// Backup tools and indexers may have read-only descriptors. SQLite in
		// the legacy app always opens its profile database for read/write.
		var descriptors, readers int
		for line := range bytes.Lines(out) {
			switch {
			case bytes.HasPrefix(line, []byte("f")):
				descriptors++
			case bytes.Equal(bytes.TrimSpace(line), []byte("ar")):
				readers++
			}
		}
		if descriptors == 0 || readers != descriptors {
			return errProfileBusy
		}
		return nil
	}
	var exit *exec.ExitError
	// lsof returns 1 and no diagnostic when no process opened the file.
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && ctx.Err() == nil {
		return nil
	}
	return errors.New("Не удалось проверить, открыт ли профиль другой Фонотекой. Завершите прежнюю сборку и повторите запуск.")
}
