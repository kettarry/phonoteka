package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/store"
	"gitlab.com/kettary/media-search/internal/torrent"
	"gitlab.com/kettary/media-search/media"
	"golang.org/x/text/encoding/charmap"
)

type Factory func(context.Context, string) (model.Adapter, error)
type Sessions interface {
	Login(context.Context, string) error
	Logout(context.Context, string) error
	Status(context.Context, string) (bool, error)
}
type Handler struct {
	port        string
	prefs       *store.Preferences
	library     *search.Library
	factory     Factory
	sessions    Sessions
	openBrowser func(context.Context, string) (string, error)
}

func New(port string, p *store.Preferences, l *search.Library, f Factory, s Sessions) *Handler {
	return &Handler{port, p, l, f, s, openBrowser}
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

var assets = map[string]struct{ file, mime string }{"/": {"index.html", "text/html; charset=utf-8"}, "/app.js": {"app.js", "text/javascript; charset=utf-8"}, "/style.css": {"style.css", "text/css; charset=utf-8"}}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
	if r.Host != "127.0.0.1:"+h.port && r.Host != "localhost:"+h.port {
		problem(w, 403, "Недопустимый адрес.")
		return
	}
	if r.Method == http.MethodGet {
		if asset, ok := assets[r.URL.Path]; ok {
			data, err := media.Assets.ReadFile("static/" + asset.file)
			if err != nil {
				problem(w, 500, "Не удалось открыть интерфейс.")
				return
			}
			w.Header().Set("Content-Type", asset.mime)
			_, _ = w.Write(data)
			return
		}
		if r.URL.Path == "/api/settings" {
			reply(w, 200, h.prefs.Get().Public())
			return
		}
		problem(w, 404, "Страница не найдена.")
		return
	}
	if r.Method != http.MethodPost {
		problem(w, 405, "Недопустимый метод.")
		return
	}
	if origin := r.Header.Values("Origin"); len(r.Header.Values("X-Media-Search")) != 1 || r.Header.Get("X-Media-Search") != "1" || len(origin) > 1 || (len(origin) == 1 && origin[0] != "http://"+r.Host) {
		problem(w, 403, "Откройте локальное приложение.")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
	if err != nil || !json.Valid(raw) || !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		problem(w, 400, "Проверьте данные запроса.")
		return
	}
	switch r.URL.Path {
	case "/api/settings":
		var s store.Settings
		if json.Unmarshal(raw, &s) != nil || h.prefs.Save(s) != nil {
			problem(w, 400, "Проверьте выбранные источники.")
			return
		}
		reply(w, 200, h.prefs.Get().Public())
	case "/api/search":
		h.find(w, r, raw)
	case "/api/download":
		h.download(w, r, raw)
	case "/api/browser":
		h.browser(w, r, raw)
	case "/api/session":
		h.session(w, r, raw)
	default:
		problem(w, 404, "Страница не найдена.")
	}
}
func (h *Handler) adapter(ctx context.Context, id string) (model.Adapter, error) {
	cfg := h.prefs.Get()
	for _, s := range cfg.Sources {
		if s.ID == id && s.Enabled {
			return h.factory(ctx, id)
		}
	}
	return nil, nil
}

type offline struct{ err error }

func (offline) Supports(s string) bool { return s == "audiobook" }
func (a offline) Search(context.Context, string, string, []string) ([]model.Item, []string, error) {
	return nil, nil, a.err
}
func (a offline) Download(context.Context, string) ([]byte, error) { return nil, a.err }
func (h *Handler) find(w http.ResponseWriter, r *http.Request, raw []byte) {
	var req struct {
		Source, Query, Mode string
		Readers             []string
	}
	req.Mode = "all"
	if json.Unmarshal(raw, &req) != nil || utf8.RuneCountInString(req.Query) > 256 || len(req.Readers) > 12 || (req.Mode != "all" && req.Mode != "any") {
		problem(w, 400, "Проверьте параметры поиска.")
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	for _, reader := range req.Readers {
		if strings.TrimSpace(reader) == "" || utf8.RuneCountInString(reader) > 96 {
			problem(w, 400, "Проверьте имена чтецов.")
			return
		}
	}
	if req.Query == "" && len(req.Readers) == 0 {
		problem(w, 400, "Введите название, автора или имя чтеца.")
		return
	}
	a, err := h.adapter(r.Context(), req.Source)
	if err != nil {
		a = offline{err}
	}
	result := search.Result{Items: []search.Recording{}, Notes: []string{"Источник отключён или отсутствует в настройках."}, Failed: true}
	if a != nil {
		result, err = h.library.Find(r.Context(), req.Source, a, "audiobook", req.Query, req.Readers, req.Mode)
		if err != nil {
			problem(w, 503, "Не удалось прочитать или обновить индекс.")
			return
		}
	}
	if req.Source == "rutracker" && result.Failed {
		term := req.Query
		if term == "" {
			term = strings.Join(req.Readers, " ")
		}
		result.ManualURL = "https://rutracker.org/forum/tracker.php"
		if encoded, err := charmap.Windows1251.NewEncoder().String(term); err == nil {
			result.ManualURL += "?nm=" + url.QueryEscape(encoded)
		}
	}
	reply(w, 200, result)
}

var unsafeName = regexp.MustCompile(`[^\pL\pN_ .()-]+`)

func (h *Handler) download(w http.ResponseWriter, r *http.Request, raw []byte) {
	var req struct{ ID string }
	if json.Unmarshal(raw, &req) != nil {
		problem(w, 400, "Проверьте ID записи.")
		return
	}
	title, data, err := h.library.Download(r.Context(), req.ID, func(id string) model.Adapter { a, _ := h.adapter(r.Context(), id); return a })
	if err != nil {
		msg := search.PublicMessage(err, "Не удалось получить .torrent. Проверьте вход и повторите поиск.")
		if errors.Is(err, search.ErrRefresh) {
			msg = search.ErrRefresh.Error()
		}
		problem(w, 422, msg)
		return
	}
	if err = torrent.Validate(data); err != nil {
		problem(w, 422, err.Error())
		return
	}
	name := []rune(strings.Trim(unsafeName.ReplaceAllString(title, "_"), " ."))
	if len(name) == 0 {
		name = []rune("Аудиокнига")
	}
	w.Header().Set("Content-Type", "application/x-bittorrent")
	w.Header().Set("Content-Disposition", "attachment; filename=book.torrent; filename*=UTF-8''"+url.PathEscape(string(name[:min(96, len(name))])+".torrent"))
	_, _ = w.Write(data)
}
func (h *Handler) session(w http.ResponseWriter, r *http.Request, raw []byte) {
	var req struct{ Source, Action string }
	if h.sessions == nil || json.Unmarshal(raw, &req) != nil || (req.Source != "rutracker" && req.Source != "kinozal" && req.Source != store.DirectNNM) {
		problem(w, 400, "Выберите встроенный трекер.")
		return
	}
	var err error
	switch req.Action {
	case "login":
		err = h.sessions.Login(r.Context(), req.Source)
	case "logout":
		err = h.sessions.Logout(r.Context(), req.Source)
	case "status":
	default:
		problem(w, 400, "Неизвестное действие.")
		return
	}
	if err != nil {
		problem(w, 422, search.PublicMessage(err, "Не удалось обновить вход. Проверьте окно приложения и повторите попытку."))
		return
	}
	saved, err := h.sessions.Status(r.Context(), req.Source)
	if err != nil {
		problem(w, 503, "Не удалось проверить сохранённый вход.")
		return
	}
	reply(w, 200, map[string]bool{"saved": saved})
}
