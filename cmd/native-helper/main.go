// Command native-helper serves the macOS app over its inherited private pipes.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kettarry/phonoteka/internal/appservice"
	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/source"
	"github.com/kettarry/phonoteka/internal/store"
)

const protocolVersion = 1

type request struct {
	V       int            `json:"v"`
	ID      string         `json:"id"`
	Op      string         `json:"op"`
	Query   string         `json:"query"`
	Readers []string       `json:"readers"`
	Mode    string         `json:"mode"`
	Source  string         `json:"source"`
	Action  string         `json:"action"`
	Sources []store.Source `json:"sources"`
	Item    string         `json:"item"`
	Kind    string         `json:"kind"`
	Path    string         `json:"path"`
}

type recording struct {
	Source          string   `json:"source,omitempty"`
	AddedAt         float64  `json:"addedAt,omitempty"`
	RequiresLogin   bool     `json:"requiresLogin,omitempty"`
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Authors         []string `json:"authors,omitempty"`
	Author          string   `json:"author,omitempty"`
	Readers         []string `json:"readers,omitempty"`
	Matched         []string `json:"matched,omitempty"`
	Duration        string   `json:"duration,omitempty"`
	Filename        string   `json:"filename,omitempty"`
	TorrentFilename string   `json:"torrentFilename,omitempty"`
	CoverURL        string   `json:"coverURL,omitempty"`
	Page            string   `json:"page,omitempty"`
	Size            *int64   `json:"size,omitempty"`
	Seeds           *int64   `json:"seeds,omitempty"`
	Observed        *float64 `json:"observed,omitempty"`
	Origin          string   `json:"origin"`
	Candidate       bool     `json:"candidate,omitempty"`
}
type sourceState struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Account   bool   `json:"account"`
	LoginPage string `json:"loginPage,omitempty"`
}
type event struct {
	CoverURL string        `json:"coverURL,omitempty"`
	External bool          `json:"external,omitempty"`
	V        int           `json:"v"`
	Type     string        `json:"type"`
	ID       string        `json:"id,omitempty"`
	Source   string        `json:"source,omitempty"`
	Items    *[]recording  `json:"items,omitempty"`
	Failed   *bool         `json:"failed,omitempty"`
	Notes    *[]string     `json:"notes,omitempty"`
	Sources  []sourceState `json:"sources,omitempty"`
	Saved    *bool         `json:"saved,omitempty"`
	Message  string        `json:"message,omitempty"`
	Code     string        `json:"code,omitempty"`
	Bytes    *int64        `json:"bytes,omitempty"`
	Total    *int64        `json:"total,omitempty"`
}

type helper struct {
	topicCovers map[string]func(context.Context, string) string
	favorites   *favoritesDB
	service     *appservice.Service
	library     *source.LibriVox
	fixture     bool
	out         *json.Encoder
	outputMu    sync.Mutex
	mu          sync.Mutex
	active      map[string]context.CancelFunc
	searches    map[string]string              // Source -> request ID of the latest search.
	downloads   map[string]map[string]download // Source -> stable recording ID -> action.
	workers     sync.WaitGroup
}

func (h *helper) emit(e event) {
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	e.V = protocolVersion
	// EOF on the app's stdin pipe cancels work if the output pipe has closed.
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
	switch r.Op {
	case "cancel":
		h.mu.Lock()
		if cancel := h.active[r.ID]; cancel != nil {
			cancel()
		}
		h.mu.Unlock()
		return
	case "search":
		if !slices.ContainsFunc(h.service.Settings().Sources, func(s store.Source) bool { return s.ID == r.Source }) {
			h.fail(r.ID, "Выберите источник поиска.")
			return
		}
	case "save":
		if !filepath.IsAbs(r.Path) || len(r.Path) > 4096 {
			h.fail(r.ID, "Выберите файл назначения.")
			return
		}
	case "cover", "settings", "setSources", "session", "shelfList", "shelfAdd", "shelfRemove":
	default:
		h.fail(r.ID, "Неизвестная операция.")
		return
	}

	h.mu.Lock()
	if _, ok := h.active[r.ID]; ok || len(h.active) >= 24 {
		h.mu.Unlock()
		h.fail(r.ID, "Операция уже выполняется или помощник занят.")
		return
	}
	var file download
	if r.Op == "shelfAdd" || (r.Op == "save" && r.Action != "shelf") {
		for _, entries := range h.downloads {
			if f, ok := entries[r.Item]; ok {
				file = f
				break
			}
		}
		if file.source == "" && r.Op == "save" {
			h.mu.Unlock()
			h.fail(r.ID, "Ссылка устарела. Повторите поиск.")
			return
		}
	}
	if r.Op == "search" {
		if cancel := h.active[h.searches[r.Source]]; cancel != nil {
			cancel()
		}
		h.searches[r.Source] = r.ID
		// A retry keeps the previous rows visible until the GUI accepts a result.
	}
	opCtx, stop := context.WithCancel(ctx)
	h.active[r.ID] = stop
	h.mu.Unlock()

	h.workers.Go(func() {
		defer stop()
		e := event{Type: "done", ID: r.ID}
		var err error
		switch r.Op {
		case "cover":
			e.CoverURL = h.catalogCover(opCtx, r.Source, r.Item)
		case "search":
			err = h.search(opCtx, r)
		case "settings":
			e.Sources = h.settings()
		case "setSources":
			err = h.service.SaveSettings(store.Settings{Sources: r.Sources})
			if err == nil {
				e.Sources = h.settings()
			}
		case "session":
			var saved bool
			saved, err = h.service.Session(opCtx, r.Source, r.Action)
			if errors.Is(err, appservice.ErrBrowserHandoff) {
				e.External = true
				err = nil
			} else {
				e.Saved = &saved
			}
		case "shelfList":
			err = h.favorites.each(opCtx, func(book recording) {
				h.emit(event{Type: "shelfItems", ID: r.ID, Items: &[]recording{book}})
			})
		case "shelfAdd":
			var book recording
			book, err = h.favorites.add(opCtx, r.Item, file.favorite)
			e.Items = &[]recording{book}
		case "shelfRemove":
			err = h.favorites.remove(opCtx, r.Item)
		case "save":
			if r.Action == "shelf" {
				var saved favorite
				saved, err = h.favorites.get(opCtx, r.Item)
				if err == nil {
					file = saved.action()
				}
			}
			if err == nil {
				err = h.save(opCtx, r, file)
			}
		}
		h.mu.Lock()
		delete(h.active, r.ID)
		if r.Op == "search" && h.searches[r.Source] == r.ID {
			delete(h.searches, r.Source)
		}
		h.mu.Unlock()
		if err != nil {
			h.emit(operationError(opCtx, r, file, err))
			return
		}
		h.emit(e)
	})
}

func operationError(ctx context.Context, r request, file download, err error) event {
	e := event{Type: "error", ID: r.ID, Message: err.Error()}
	var auth source.LoginRequired
	switch {
	case errors.Is(err, errPartialCopy): // Preserve the file-recovery message even after cancellation.
	case ctx.Err() != nil:
		e.Message = "Операция отменена."
	case r.Op == "save" && errors.As(err, &auth):
		e.Code, e.Source = "login_required", file.source
	}
	return e
}

func (h *helper) catalogCover(ctx context.Context, sourceID, topic string) string {
	find := h.topicCovers[sourceID]
	if find == nil || search.ReleasePage(sourceID, topic, "") == "" {
		return ""
	}
	for _, source := range h.service.Settings().Sources {
		if source.ID == sourceID && source.Enabled {
			return find(ctx, topic)
		}
	}
	return ""
}

func (h *helper) settings() []sourceState {
	cfg := h.service.Settings()
	rows := make([]sourceState, 0, len(cfg.Sources))
	for _, s := range cfg.Sources {
		rows = append(rows, sourceState{s.ID, s.Name, s.Enabled, slices.Contains(cfg.SessionSources, s.ID), appservice.LoginPageURL(s.ID)})
	}
	return rows
}

func serve(in io.Reader, out io.Writer, service *appservice.Service, fixture bool, profile string) error {
	ctx, cancel := context.WithCancel(context.Background())
	favorites := &favoritesDB{profile: profile}
	defer favorites.close()
	h := helper{favorites: favorites, service: service, library: source.NewLibriVox(), fixture: fixture, out: json.NewEncoder(out), active: make(map[string]context.CancelFunc), searches: make(map[string]string), downloads: make(map[string]map[string]download)}
	if !fixture {
		// Metadata requests are public and never carry the user's session.
		client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		h.topicCovers = map[string]func(context.Context, string) string{
			"librivox":  h.library.TopicCover,
			"rutor":     source.NewRuTor().TopicCover,
			"rutracker": source.NewRuTracker(client).TopicCover,
			"kinozal":   source.NewKinozal(client).TopicCover,
			"nnmclub":   source.NewNNMClubWithClient(client).TopicCover,
		}
	}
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

func run() error {
	fixture := flag.Bool("fixture", false, "use only deterministic offline test sources")
	profile := flag.String("profile", "", "absolute profile directory")
	resources := flag.String("resources", "", "absolute bundle resource directory")
	flag.Parse()
	if *fixture {
		s, close, err := newFixture()
		if err != nil {
			return errors.New("Не удалось открыть тестовую фонотеку.")
		}
		defer close()
		if *profile != "" && !filepath.IsAbs(*profile) {
			return errors.New("Укажите абсолютный путь к тестовому профилю.")
		}
		return serve(os.Stdin, os.Stdout, s, true, *profile)
	}
	if !filepath.IsAbs(*profile) || !filepath.IsAbs(*resources) {
		return errors.New("Не найдены папки профиля и ресурсов Фонотеки.")
	}
	exe, err := os.Executable()
	if err != nil {
		return errors.New("Не удалось найти программу входа.")
	}
	if err := os.Setenv("PHONOTEKA_BROWSER_HANDOFF", "1"); err != nil {
		return errors.New("Не удалось настроить переход в браузер.")
	}
	s, err := appservice.Open(context.Background(), *profile, *resources, filepath.Join(filepath.Dir(exe), "tracker-login"))
	if err != nil {
		return err
	}
	defer s.Close()
	return serve(os.Stdin, os.Stdout, s, false, *profile)
}

func main() {
	syscall.Umask(0077)
	signal.Ignore(syscall.SIGPIPE)
	if err := run(); err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(event{V: protocolVersion, Type: "error", Message: err.Error()})
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
