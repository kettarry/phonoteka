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

	"gitlab.com/kettary/media-search/internal/appservice"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/store"
	"gitlab.com/kettary/media-search/media"
)

type Factory = appservice.Factory
type Sessions = appservice.Sessions
type Handler struct {
	port        string
	service     *appservice.Service
	openBrowser func(context.Context, string) (string, error)
}

func New(port string, p *store.Preferences, l *search.Library, f Factory, s Sessions) *Handler {
	return WithService(port, appservice.New(p, l, f, s))
}
func WithService(port string, s *appservice.Service) *Handler {
	return &Handler{port: port, service: s, openBrowser: openBrowser}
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
			reply(w, 200, h.service.Settings())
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
		if json.Unmarshal(raw, &s) != nil || h.service.SaveSettings(s) != nil {
			problem(w, 400, "Проверьте выбранные источники.")
			return
		}
		reply(w, 200, h.service.Settings())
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
func (h *Handler) find(w http.ResponseWriter, r *http.Request, raw []byte) {
	var req struct {
		Source, Query, Mode string
		Readers             []string
	}
	req.Mode = "all"
	if json.Unmarshal(raw, &req) != nil {
		problem(w, 400, "Проверьте параметры поиска.")
		return
	}
	result, err := h.service.Find(r.Context(), req.Source, req.Query, req.Readers, req.Mode)
	if err != nil {
		serviceError(w, 503, err)
		return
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
	title, data, err := h.service.Torrent(r.Context(), req.ID)
	if err != nil {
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
	if json.Unmarshal(raw, &req) != nil {
		problem(w, 400, "Выберите встроенный трекер.")
		return
	}
	saved, err := h.service.Session(r.Context(), req.Source, req.Action)
	if err != nil {
		serviceError(w, 422, err)
		return
	}
	reply(w, 200, map[string]bool{"saved": saved})
}

func serviceError(w http.ResponseWriter, fallback int, err error) {
	var invalid appservice.InvalidInput
	status := fallback
	switch {
	case errors.As(err, &invalid):
		status = 400
	case errors.Is(err, appservice.ErrSessionStatus):
		status = 503
	}
	problem(w, status, err.Error())
}
