package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/store"
)

type download struct {
	source, address, ext, torrent, topic, publicToken, lookupID, title string
	favorite                                                           *favorite
	snapshotSize                                                       int
	expires                                                            time.Time
}

func filename(title, ext string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("/\\:", r) {
			return '-'
		}
		return r
	}, title)
	name = strings.Trim(name, " .")
	if name == "" {
		name = "Аудиокнига"
	}
	// Bound the UTF-8 byte length for the destination filesystem.
	if len(name) > 200 {
		name = name[:200]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	return name + ext
}

// Keep the destination intact until download, validation and close have succeeded.
func atomicSave(ctx context.Context, destination string, write func(*os.File) error) error {
	before, err := os.Lstat(destination)
	if err != nil && !errors.Is(err, os.ErrNotExist) || before != nil && !before.Mode().IsRegular() {
		return errors.New("Выберите обычный файл в доступной папке.")
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".fonoteka-*")
	if err != nil {
		return errors.New("Не удалось создать файл. Выберите другую папку.")
	}
	defer os.Remove(f.Name())
	err = write(f)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return errors.New("Не удалось завершить запись файла.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	conflict := errors.New("Файл назначения изменился. Выберите имя для сохранения ещё раз.")
	if before == nil {
		err = publishNew(f.Name(), destination)
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOSYS) {
			// exFAT on macOS rejects RENAME_EXCL. Copy the validated file to an
			// exclusively created descriptor; a competing path is never replaced.
			input, openErr := os.Open(f.Name())
			if openErr != nil {
				return errors.New("Не удалось прочитать подготовленный файл.")
			}
			defer input.Close()
			err = copyExclusive(ctx, input, destination)
		}
		if errors.Is(err, errPartialCopy) {
			return err
		}
		if errors.Is(err, os.ErrExist) {
			return conflict
		}
	} else {
		now, statErr := os.Lstat(destination)
		if statErr != nil || !os.SameFile(before, now) || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()) {
			return conflict
		}
		err = os.Rename(f.Name(), destination)
	}
	if err != nil {
		return errors.New("Не удалось сохранить файл. Выберите другую папку.")
	}
	return nil
}

type cancellableReader struct {
	ctx context.Context
	r   io.Reader
}

func (r cancellableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

var errPartialCopy = errors.New("В выбранной папке могла остаться неполная копия файла.")

// An exFAT target is visible while copying. After exclusive creation, release
// unused space on our open descriptor only. Never unlink the public pathname:
// another process can replace it between an identity check and unlink.
func copyExclusive(ctx context.Context, src io.Reader, destination string) error {
	target, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, cancellableReader{ctx, src})
	if err == nil {
		err = target.Sync()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = target.Truncate(0)
		_ = target.Close()
		if ctx.Err() != nil {
			return fmt.Errorf("Сохранение отменено. %w", errPartialCopy)
		}
		return fmt.Errorf("Не удалось завершить копирование. %w", errPartialCopy)
	}
	ours, statErr := target.Stat()
	current, pathErr := os.Lstat(destination)
	closeErr := target.Close()
	if statErr != nil || pathErr != nil || !os.SameFile(ours, current) {
		return fmt.Errorf("Файл назначения изменился во время копирования. %w", errPartialCopy)
	}
	if closeErr != nil {
		return fmt.Errorf("Не удалось завершить запись файла. %w", errPartialCopy)
	}
	return nil
}

func (h *helper) search(ctx context.Context, r request) error {
	if r.Mode == "" {
		r.Mode = "all"
	}
	result, err := h.service.Find(ctx, r.Source, r.Query, r.Readers, r.Mode)
	if err != nil {
		return err
	}
	return h.results(ctx, r.ID, r.Source, result)
}

func (h *helper) results(ctx context.Context, id, sourceID string, result search.Result) error {
	rows := make([]recording, 0, len(result.Items)+len(result.Candidates))
	pending := make(map[string]download)
	if result.Notes == nil {
		result.Notes = []string{}
	}
	e := event{V: protocolVersion, Type: "results", ID: id, Source: sourceID, Items: &rows, Failed: &result.Failed, Notes: &result.Notes}
	// The Swift pipe reader rejects lines larger than 2 MiB. Count each row
	// before assembling the full event to bound memory used for encoding.
	const maxFrame = 2 << 20
	frameError := errors.New("Источник вернул слишком большой ответ. Уточните запрос.")
	envelope, err := json.Marshal(e)
	if err != nil || len(envelope) > maxFrame {
		return frameError
	}
	frameSize := len(envelope)
	for group, items := range [][]search.Recording{result.Items, result.Candidates} {
		for _, it := range items {
			digest := sha256.Sum256([]byte(sourceID + "\x00" + it.SourceItemID))
			key := hex.EncodeToString(digest[:])
			r := recording{ID: key, Title: it.Title, Author: it.Author, Authors: it.Authors, Readers: it.Readers, Matched: it.Matched, Duration: it.Duration, Size: it.Size, Seeds: it.Seeds, Observed: it.Observed, Origin: it.Origin, Candidate: group == 1, Page: it.PageURL, CoverURL: it.CoverURL}
			f := download{source: sourceID, torrent: it.Download, expires: time.Now().Add(24 * time.Hour)}
			if sourceID == "librivox" && it.Direct != "" && group == 0 {
				if u, err := url.Parse(it.Direct); err == nil {
					switch ext := strings.ToLower(path.Ext(u.Path)); ext {
					case ".zip", ".m4b":
						f.address, f.ext = it.Direct, ext
					}
				}
			}
			if !r.Candidate && it.Download == "" && (sourceID == "rutracker" || sourceID == "kinozal") &&
				(it.Origin == "catalog" || it.Details["origin"] == "catalog") &&
				it.PageURL != "" && it.PageURL == search.ReleasePage(sourceID, it.SourceItemID, "") {
				f.topic = it.SourceItemID
				r.RequiresLogin = true
			}
			if f.address != "" {
				r.Filename = filename(it.Title, f.ext)
			}
			if (f.torrent != "" || f.topic != "") && group == 0 {
				if r.Filename == "" {
					r.Filename = filename(it.Title, ".torrent")
				} else {
					r.TorrentFilename = filename(it.Title, ".torrent")
				}
			}
			encoded, err := json.Marshal(r)
			frameSize += len(encoded) + 1
			if err != nil || frameSize > maxFrame {
				return frameError
			}
			fav := newFavorite(sourceID, it, r)
			f.favorite, f.snapshotSize = &fav, len(encoded)+len(fav.Audio)+len(fav.Torrent)
			pending[key] = f
			rows = append(rows, r)
		}
	}
	h.mu.Lock()
	if ctx.Err() != nil || h.searches[sourceID] != id {
		h.mu.Unlock()
		return context.Canceled
	}
	// Swift can stop a request after its results were written to the pipe but
	// before they were applied. Keep the recent actions for rows still on screen.
	retainActions(pending, h.downloads[sourceID], time.Now())
	h.downloads[sourceID] = pending
	h.mu.Unlock()
	h.emit(e)
	return nil
}

// Always keep the latest complete batch. Bound older actions independently so
// a slow or cancelled UI can still act on a previous batch without an unbounded cache.
func retainActions(current, previous map[string]download, now time.Time) {
	const maxPrevious = 8192
	keys := make([]string, 0, len(previous))
	for key, action := range previous {
		if _, ok := current[key]; !ok && now.Before(action.expires) {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(previous[b].expires.Compare(previous[a].expires), strings.Compare(a, b))
	})
	keys = keys[:min(len(keys), maxPrevious)]
	// Keep older download handles even when their full display metadata would
	// exceed the size of one complete results frame.
	snapshotBudget := 2 << 20
	for _, key := range keys {
		old := previous[key]
		if old.snapshotSize > snapshotBudget {
			old.favorite, old.snapshotSize = nil, 0
		}
		snapshotBudget -= old.snapshotSize
		current[key] = old
	}
}

func (h *helper) save(ctx context.Context, r request, file download) error {
	if !file.expires.IsZero() && time.Now().After(file.expires) {
		return search.ErrRefresh
	}
	if !slices.ContainsFunc(h.service.Settings().Sources, func(s store.Source) bool { return s.ID == file.source && s.Enabled }) {
		return errors.New("Источник выключен. Включите его и повторите поиск.")
	}
	switch r.Kind {
	case "", "audio":
		if file.address != "" {
			break
		}
		if r.Kind == "audio" {
			return search.ErrRefresh
		}
		fallthrough
	case "torrent":
		if file.torrent == "" && file.topic == "" && file.publicToken == "" && file.lookupID == "" {
			return search.ErrRefresh
		}
		file.address = ""
	default:
		return errors.New("Выберите формат загрузки.")
	}
	return atomicSave(ctx, r.Path, func(w *os.File) error {
		// The source streams directly to a seekable file for structure checks.
		// Read its byte count periodically; catalog size is only an estimate.
		progressCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(300 * time.Millisecond)
			defer ticker.Stop()
			var last int64
			for {
				select {
				case <-progressCtx.Done():
					return
				case <-ticker.C:
					if info, err := w.Stat(); err == nil && info.Size() != last {
						last = info.Size()
						value := last
						h.emit(event{Type: "progress", ID: r.ID, Bytes: &value})
					}
				}
			}
		}()
		zero := int64(0)
		h.emit(event{Type: "progress", ID: r.ID, Bytes: &zero})
		err := h.copyFile(ctx, file, w)
		stop()
		<-done
		if err == nil {
			if info, e := w.Stat(); e == nil {
				size := info.Size()
				h.emit(event{Type: "progress", ID: r.ID, Bytes: &size, Total: &size})
			}
		}
		return err
	})
}

func (h *helper) copyFile(ctx context.Context, f download, dst *os.File) error {
	if f.address != "" {
		if h.fixture {
			return writeFixtureZIP(dst)
		}
		return h.library.WriteAudio(ctx, f.address, dst)
	}
	var data []byte
	var err error
	if f.topic != "" {
		data, err = h.service.CatalogTorrent(ctx, f.source, f.topic)
	} else if f.publicToken != "" || f.lookupID != "" {
		data, err = h.service.RecordingTorrent(ctx, f.source, f.lookupID, f.title, f.publicToken)
	} else {
		_, data, err = h.service.Torrent(ctx, f.torrent)
	}
	if err != nil {
		return err
	}
	if n, err := dst.Write(data); err != nil || n != len(data) {
		return errors.New("Не удалось записать файл. Проверьте свободное место и доступ к папке.")
	}
	return nil
}
