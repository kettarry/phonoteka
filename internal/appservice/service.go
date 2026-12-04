package appservice

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/session"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
	"gitlab.com/kettary/media-search/internal/torrent"
	"golang.org/x/text/encoding/charmap"
)

type Factory func(context.Context, string) (model.Adapter, error)
type Sessions interface {
	Login(context.Context, string) error
	Logout(context.Context, string) error
	Status(context.Context, string) (bool, error)
}

type Service struct {
	prefs    *store.Preferences
	library  *search.Library
	factory  Factory
	sessions Sessions
	once     sync.Once
	close    func()
}

// New binds existing resources. The caller retains ownership of its index.
func New(p *store.Preferences, l *search.Library, f Factory, s Sessions) *Service {
	return &Service{prefs: p, library: l, factory: f, sessions: s}
}
func (s *Service) Settings() store.PublicSettings { return s.prefs.Get().Public() }
func (s *Service) SaveSettings(v store.Settings) error {
	if err := s.prefs.Save(v); err != nil {
		return errors.New("Не удалось сохранить настройки. Проверьте выбранные источники и доступ к профилю.")
	}
	return nil
}
func (s *Service) enabled(id string) bool {
	for _, src := range s.prefs.Get().Sources {
		if src.ID == id {
			return src.Enabled
		}
	}
	return false
}
func (s *Service) adapter(ctx context.Context, id string) (model.Adapter, error) {
	if !s.enabled(id) {
		return nil, nil
	}
	return s.factory(ctx, id)
}

type offline struct{ err error }

func (offline) Supports(s string) bool { return s == "audiobook" }
func (a offline) Search(context.Context, string, string, []string) ([]model.Item, []string, error) {
	return nil, nil, a.err
}
func (a offline) Download(context.Context, string) ([]byte, error) { return nil, a.err }

type InvalidInput string

func (e InvalidInput) Error() string { return string(e) }

func (s *Service) Find(ctx context.Context, source, query string, readers []string, mode string) (search.Result, error) {
	if utf8.RuneCountInString(query) > 256 || len(readers) > 12 || mode != "all" && mode != "any" {
		return search.Result{}, InvalidInput("Проверьте параметры поиска.")
	}
	query = strings.TrimSpace(query)
	for _, reader := range readers {
		if strings.TrimSpace(reader) == "" || utf8.RuneCountInString(reader) > 96 {
			return search.Result{}, InvalidInput("Проверьте имена чтецов.")
		}
	}
	if query == "" && len(readers) == 0 {
		return search.Result{}, InvalidInput("Введите название, автора или имя чтеца.")
	}
	a, err := s.adapter(ctx, source)
	if err != nil {
		a = offline{err}
	}
	result := search.Result{Items: []search.Recording{}, Notes: []string{"Источник отключён или отсутствует в настройках."}, Failed: true}
	if a != nil {
		result, err = s.library.Find(ctx, source, a, "audiobook", query, readers, mode)
		if err != nil {
			return result, errors.New("Не удалось прочитать или обновить индекс.")
		}
	}
	if source == "rutracker" && result.Failed {
		term := query
		if term == "" {
			term = strings.Join(readers, " ")
		}
		result.ManualURL = "https://rutracker.org/forum/tracker.php"
		if encoded, err := charmap.Windows1251.NewEncoder().String(term); err == nil {
			result.ManualURL += "?nm=" + url.QueryEscape(encoded)
		}
	}
	return result, nil
}
func (s *Service) Torrent(ctx context.Context, handle string) (string, []byte, error) {
	title, data, err := s.library.Download(ctx, handle, func(id string) model.Adapter { a, _ := s.adapter(ctx, id); return a })
	return checkedTorrent(title, data, err)
}

// CatalogTorrent downloads a catalog entry using its confirmed public topic
// ID. RuTracker and Kinozal use that ID for the file endpoint. NNM-Club
// assigns a different attachment ID, which must come from the live listing.
func (s *Service) CatalogTorrent(ctx context.Context, id, topic string) ([]byte, error) {
	if (id != "rutracker" && id != "kinozal") || search.ReleasePage(id, topic, "") == "" || !s.enabled(id) {
		return nil, search.ErrRefresh
	}
	saved, err := s.Session(ctx, id, "status")
	if err != nil {
		return nil, err
	}
	if !saved {
		return nil, source.LoginRequired("Для получения .torrent войдите в аккаунт источника.")
	}
	return s.RecordingTorrent(ctx, id, topic, "", topic)
}

// RecordingTorrent downloads using a public reference or restores the current
// attachment for the saved recording ID with the source's active session.
func (s *Service) RecordingTorrent(ctx context.Context, id, releaseID, title, token string) ([]byte, error) {
	a, err := s.adapter(ctx, id)
	if err != nil {
		return nil, errors.New(search.PublicMessage(err, "Не удалось открыть сессию источника."))
	}
	if a == nil {
		return nil, search.ErrRefresh
	}
	_, b, err := search.DownloadRecording(ctx, a, "audiobook", releaseID, title, token)
	_, b, err = checkedTorrent(title, b, err)
	return b, err
}

func checkedTorrent(title string, data []byte, err error) (string, []byte, error) {
	var login source.LoginRequired
	if errors.As(err, &login) {
		return "", nil, login
	}
	if err != nil {
		if errors.Is(err, search.ErrRefresh) {
			return "", nil, search.ErrRefresh
		}
		return "", nil, errors.New(search.PublicMessage(err, "Не удалось получить .torrent. Проверьте вход и повторите поиск."))
	}
	if err = torrent.Validate(data); err != nil {
		return "", nil, err
	}
	return title, data, nil
}

const ErrBrowserHandoff = session.ErrBrowserHandoff

var ErrSessionStatus = errors.New("Не удалось проверить сохранённый вход.")

func (s *Service) Session(ctx context.Context, id, action string) (bool, error) {
	if s.sessions == nil || !slices.Contains(s.Settings().SessionSources, id) {
		return false, InvalidInput("Выберите встроенный трекер.")
	}
	var err error
	switch action {
	case "login":
		err = s.sessions.Login(ctx, id)
	case "logout":
		err = s.sessions.Logout(ctx, id)
	case "status":
	default:
		return false, InvalidInput("Неизвестное действие.")
	}
	if err != nil {
		if errors.Is(err, ErrBrowserHandoff) {
			return false, ErrBrowserHandoff
		}
		return false, errors.New(search.PublicMessage(err, "Не удалось обновить вход. Проверьте окно приложения и повторите попытку."))
	}
	saved, err := s.sessions.Status(ctx, id)
	if err != nil {
		return false, ErrSessionStatus
	}
	return saved, nil
}

var loginPages = map[string]string{
	"rutracker":     "https://rutracker.org/forum/login.php",
	"kinozal":       "https://kinozal.me/login.php",
	store.DirectNNM: "https://nnmclub.to/forum/login.php",
}

func PageURL(action, source, id, page string) string {
	switch action {
	case "login":
		if id == "" {
			return loginPages[source]
		}
	case "release":
		return search.ReleasePage(source, id, page)
	}
	return ""
}
