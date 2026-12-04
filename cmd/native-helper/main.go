// Command native-helper serves the prototype app over its inherited private pipes.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"gitlab.com/kettary/media-search/internal/source"
)

const protocolVersion = 1

type request struct {
	V     int    `json:"v"`
	ID    string `json:"id"`
	Op    string `json:"op"`
	Query string `json:"query"`
	Item  string `json:"item"`
	Path  string `json:"path"`
}

type recording struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Author   string   `json:"author,omitempty"`
	Readers  []string `json:"readers,omitempty"`
	Duration string   `json:"duration,omitempty"`
	Filename string   `json:"filename,omitempty"`
}

type event struct {
	V       int          `json:"v"`
	Type    string       `json:"type"`
	ID      string       `json:"id,omitempty"`
	Source  string       `json:"source,omitempty"`
	Items   *[]recording `json:"items,omitempty"`
	Message string       `json:"message,omitempty"`
}

type helper struct {
	library   *source.LibriVox
	fixture   bool
	out       *json.Encoder
	outputMu  sync.Mutex
	mu        sync.Mutex
	active    map[string]context.CancelFunc
	searchID  string // Only the latest search may publish new download handles.
	downloads map[string]download
	workers   sync.WaitGroup
}

func (h *helper) emit(e event) {
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	e.V = protocolVersion
	// A closed stdout has no recipient. EOF on the app's stdin pipe cancels
	// work and lets pending saves remove their temporary files.
	_ = h.out.Encode(e)
}

func (h *helper) fail(id, message string) { h.emit(event{Type: "error", ID: id, Message: message}) }

func (h *helper) dispatch(ctx context.Context, r request) {
	if len(r.ID) > 128 || strings.TrimSpace(r.ID) == "" {
		h.fail("", "У операции отсутствует допустимый идентификатор.")
		return
	}
	if r.V != protocolVersion {
		h.fail(r.ID, "Несовместимая версия протокола.")
		return
	}
	r.Query = strings.TrimSpace(r.Query)
	switch r.Op {
	case "cancel":
		h.mu.Lock()
		if cancel := h.active[r.ID]; cancel != nil {
			cancel()
		}
		h.mu.Unlock()
		return
	case "search":
		if r.Query == "" || utf8.RuneCountInString(r.Query) > 256 {
			h.fail(r.ID, "Введите запрос длиной до 256 символов.")
			return
		}
	case "save":
		if !filepath.IsAbs(r.Path) || len(r.Path) > 4096 {
			h.fail(r.ID, "Выберите файл назначения.")
			return
		}
	default:
		h.fail(r.ID, "Неизвестная операция.")
		return
	}

	h.mu.Lock()
	if _, ok := h.active[r.ID]; ok || len(h.active) >= 8 {
		h.mu.Unlock()
		h.fail(r.ID, "Операция уже выполняется или помощник занят.")
		return
	}
	var file download
	if r.Op == "save" {
		var ok bool
		file, ok = h.downloads[r.Item]
		if !ok {
			h.mu.Unlock()
			h.fail(r.ID, "Ссылка устарела. Повторите поиск.")
			return
		}
	} else {
		if cancel := h.active[h.searchID]; cancel != nil {
			cancel()
		}
		h.searchID = r.ID
		clear(h.downloads)
	}

	opCtx, stop := context.WithCancel(ctx)
	h.active[r.ID] = stop
	h.mu.Unlock()

	h.workers.Go(func() {
		defer stop()
		var err error
		if r.Op == "search" {
			err = h.search(opCtx, r)
		} else {
			err = atomicSave(opCtx, r.Path, func(w *os.File) error { return h.copyFile(opCtx, file, w) })
		}

		h.mu.Lock()
		delete(h.active, r.ID)
		if r.Op == "search" && h.searchID == r.ID {
			h.searchID = ""
		}
		h.mu.Unlock()
		if err != nil {
			if opCtx.Err() != nil {
				h.fail(r.ID, "Операция отменена.")
				return
			}
			h.fail(r.ID, err.Error())
			return
		}
		h.emit(event{Type: "done", ID: r.ID})
	})
}

func serve(in io.Reader, out io.Writer, fixture bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	h := helper{library: source.NewLibriVox(), fixture: fixture, out: json.NewEncoder(out), active: make(map[string]context.CancelFunc), downloads: make(map[string]download)}
	defer func() { cancel(); h.workers.Wait() }()
	h.emit(event{Type: "ready"})
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		var r request
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			h.fail("", "Повреждённое сообщение протокола.")
			continue
		}
		h.dispatch(ctx, r)
	}
	if scanner.Err() != nil {
		return errors.New("не удалось прочитать сообщение протокола")
	}
	return nil
}

func main() {
	// When the app exits abruptly, both pipes can close in either order.
	signal.Ignore(syscall.SIGPIPE)
	fixture := flag.Bool("fixture", false, "use only deterministic offline test sources")
	flag.Parse()
	if err := serve(os.Stdin, os.Stdout, *fixture); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
