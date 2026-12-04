package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/torrent"
)

type download struct {
	address string
	ext     string
	fixture bool
}

func bookFile(item model.Item) download {
	if u, err := url.Parse(item.Direct); err == nil {
		switch ext := strings.ToLower(path.Ext(u.Path)); ext {
		case ".m4b", ".zip":
			return download{address: item.Direct, ext: ext}
		}
	}
	if item.Torrent != "" {
		return download{address: item.Torrent, ext: ".torrent"}
	}
	return download{}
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

func (h *helper) results(ctx context.Context, id, label string, items []model.Item) error {
	rows := make([]recording, 0, len(items))
	pending := make(map[string]download)
	// Reserve room for the envelope, including the escaped 128-byte request ID.
	const maxFrame = 2 << 20 // Also enforced by the Swift pipe reader.
	frameSize := 1024
	for _, it := range items {
		key := rand.Text()
		f := bookFile(it)
		r := recording{ID: key, Title: it.Title, Author: it.Author, Readers: it.Readers, Duration: it.Duration}
		if h.fixture {
			f = download{fixture: true, ext: ".torrent"}
		}
		if f.ext != "" {
			r.Filename = filename(it.Title, f.ext)
			pending[key] = f
		}
		encoded, err := json.Marshal(r)
		if err != nil {
			return err
		}
		frameSize += len(encoded) + 1
		if frameSize > maxFrame {
			return errors.New("Источник вернул слишком большой ответ. Уточните запрос.")
		}
		rows = append(rows, r)
	}
	h.mu.Lock()
	if ctx.Err() != nil || h.searchID != id {
		h.mu.Unlock()
		return context.Canceled
	}
	maps.Copy(h.downloads, pending)
	h.mu.Unlock()
	h.emit(event{Type: "results", ID: id, Source: label, Items: &rows})
	return nil
}

func (h *helper) search(ctx context.Context, r request) error {
	if h.fixture {
		if err := h.results(ctx, r.ID, "Тестовая библиотека", []model.Item{{Title: "Детство", Author: "Лев Толстой", Readers: []string{"Первый чтец"}}}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		return h.results(ctx, r.ID, "Тестовый каталог", []model.Item{{Title: "Детство. Второе исполнение", Author: "Лев Толстой", Readers: []string{"Второй чтец"}}})
	}
	items, _, err := h.library.Search(ctx, "audiobook", r.Query, nil)
	if e := h.results(ctx, r.ID, "LibriVox", items); e != nil {
		return e
	}
	return err
}

const fixtureTorrent = "d4:infod6:lengthi1e4:name11:fixture.txt12:piece lengthi16384e6:pieces20:01234567890123456789ee"

func (h *helper) copyFile(ctx context.Context, f download, w *os.File) error {
	if f.ext != ".torrent" {
		return h.library.WriteAudio(ctx, f.address, w)
	}
	var b []byte
	if f.fixture {
		b = []byte(fixtureTorrent)
	} else {
		var err error
		b, err = h.library.Download(ctx, f.address)
		if err != nil {
			return err
		}
	}
	if err := torrent.Validate(b); err != nil {
		return err
	}
	if _, err := w.Write(b); err != nil {
		return errors.New("Не удалось записать файл. Проверьте свободное место и доступ к папке.")
	}
	return nil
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
		// A hard link publishes the complete file only if the name is still free.
		err = os.Link(f.Name(), destination)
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
