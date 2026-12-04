// Package session manages isolated, profile-specific tracker sessions on macOS.
// Cookie values stay in the local process, its private login pipe and Keychain.
package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type publicError string

func (e publicError) Error() string         { return string(e) }
func (e publicError) PublicMessage() string { return string(e) }

const (
	errSource      publicError = "У этого источника нет отдельной сессии."
	errLogin       publicError = "Вход не завершён. Откройте окно входа ещё раз."
	errExternal    publicError = "Страница источника открыта в браузере для ручного поиска."
	errCancelled   publicError = "Вход отменён."
	errHelper      publicError = "Не удалось открыть окно входа. Проверьте, что tracker-login находится рядом с приложением."
	errBusy        publicError = "Окно входа уже открыто."
	errVault       publicError = "Не удалось открыть сессию в Связке ключей macOS."
	errDestination publicError = "Источник перенаправил запрос на непроверенный адрес."
)

// ErrBrowserHandoff requests that the native app open the verified page in
// the user's browser. No new cookies were collected by the login helper.
const ErrBrowserHandoff publicError = "Продолжите в браузере."

const maxSessionSize = 256 << 10

type savedCookie struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Domain  string `json:"domain"`
	Path    string `json:"path"`
	Expires int64  `json:"expires,omitempty"`
	Secure  bool   `json:"secure"`
}

// Keep browser-verification and analytics data outside the tracker session.
// This also applies to cookies imported by previous versions of tracker-login.
func unrelatedCookie(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "cf_clearance", "__cf_bm", "_cfuvid", "_ga", "_gid":
		return true
	}
	return strings.HasPrefix(name, "cf_chl_") || strings.HasPrefix(name, "_ga_") || strings.HasPrefix(name, "_ym_")
}

func (c savedCookie) valid(host string, now time.Time) bool {
	if unrelatedCookie(c.Name) || strings.TrimPrefix(strings.ToLower(c.Domain), ".") != host || !strings.HasPrefix(c.Path, "/") || c.Expires != 0 && c.Expires <= now.Unix() {
		return false
	}
	cookie := http.Cookie{Name: c.Name, Value: c.Value, Path: c.Path}
	return cookie.Valid() == nil
}

type vault interface {
	read(account string) ([]byte, error)
	write(account string, data []byte) error
}
type tracker struct {
	host, account string
	mu            sync.Mutex
	loaded        bool
	cookies       []savedCookie
	guest         *cookiejar.Jar // Never persisted or counted as a saved login.
	generation    uint64
	cancel        context.CancelFunc
}
type Manager struct {
	trackers map[string]*tracker
	vault    vault
	login    func(context.Context, string) ([]savedCookie, error)
}

func New(dataDir, helperPath string) *Manager {
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	prefix := hex.EncodeToString(sum[:]) + "/"
	m := &Manager{vault: systemVault{}, trackers: map[string]*tracker{}}
	for id, host := range map[string]string{"rutracker": "rutracker.org", "kinozal": "kinozal.me", "nnmclub": "nnmclub.to"} {
		m.trackers[id] = &tracker{host: host, account: prefix + id}
	}
	m.login = func(ctx context.Context, id string) ([]savedCookie, error) {
		if !filepath.IsAbs(helperPath) {
			return nil, errHelper
		}
		cmd := exec.CommandContext(ctx, helperPath, id)
		// Stdout is an anonymous pipe. Never attach stderr or forward helper output to logs.
		cmd.Stderr = io.Discard
		data, err := cmd.Output()
		var exitErr *exec.ExitError
		if ctx.Err() != nil || errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
			return nil, errCancelled
		}
		if exitErr != nil && exitErr.ExitCode() == 4 {
			return nil, ErrBrowserHandoff
		}
		if exitErr != nil && exitErr.ExitCode() == 3 {
			return nil, errExternal
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return nil, errHelper
		}
		if err != nil || len(data) > maxSessionSize {
			return nil, errLogin
		}
		var result []savedCookie
		if err := json.Unmarshal(data, &result); err != nil {
			return nil, errLogin
		}
		return result, nil
	}
	return m
}
func (m *Manager) load(t *tracker) error {
	if t.loaded {
		return nil
	}
	data, err := m.vault.read(t.account)
	if err != nil || len(data) > maxSessionSize {
		return errVault
	}
	var cookies []savedCookie
	if len(data) > 0 && json.Unmarshal(data, &cookies) != nil {
		return errVault
	}
	t.cookies = slices.DeleteFunc(cookies, func(c savedCookie) bool { return unrelatedCookie(c.Name) })
	t.loaded = true
	return nil
}
func (m *Manager) save(t *tracker, cookies []savedCookie) error {
	var data []byte
	if len(cookies) > 0 {
		var err error
		data, err = json.Marshal(cookies)
		if err != nil || len(data) > maxSessionSize {
			return errVault
		}
	}
	if err := m.vault.write(t.account, data); err != nil {
		return errVault
	}
	t.loaded = true
	t.cookies = cookies
	return nil
}
func (m *Manager) Status(ctx context.Context, id string) (bool, error) {
	t := m.trackers[id]
	if t == nil {
		return false, errSource
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := m.load(t); err != nil {
		return false, err
	}
	now := time.Now()
	for _, c := range t.cookies {
		if c.valid(t.host, now) {
			return true, nil
		}
	}
	return false, nil
}
func (m *Manager) Login(ctx context.Context, id string) error {
	t := m.trackers[id]
	if t == nil {
		return errSource
	}
	t.mu.Lock()
	if t.cancel != nil {
		t.mu.Unlock()
		return errBusy
	}
	window, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.mu.Unlock()
	defer cancel()
	cookies, err := m.login(window, id)
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.cancel = nil }()
	if window.Err() != nil || errors.Is(err, errCancelled) {
		return errCancelled
	}
	if errors.Is(err, ErrBrowserHandoff) || errors.Is(err, errExternal) || errors.Is(err, errHelper) {
		return err
	}
	if err != nil {
		return errLogin
	}
	valid := make([]savedCookie, 0, len(cookies))
	now := time.Now()
	for _, c := range cookies {
		if c.valid(t.host, now) {
			valid = append(valid, c)
		}
	}
	if len(valid) == 0 {
		return errLogin
	}
	if err := m.save(t, valid); err != nil {
		return err
	}
	t.guest = nil
	t.generation++
	return nil
}
func (m *Manager) Logout(ctx context.Context, id string) error {
	t := m.trackers[id]
	if t == nil {
		return errSource
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.cancel != nil {
		t.cancel()
	}
	if err := m.save(t, nil); err != nil {
		return err
	}
	t.guest = nil
	t.generation++
	return nil
}

// Generation identifies a login across requests so a late denial cannot revoke
// a more recent login completed while the request was in flight.
func (m *Manager) Generation(id string) uint64 {
	t := m.trackers[id]
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

func (m *Manager) Invalidate(id string, generation uint64) error {
	t := m.trackers[id]
	if t == nil {
		return errSource
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.generation != generation {
		return nil
	}
	if err := m.save(t, nil); err != nil {
		return err
	}
	t.guest = nil
	t.generation++
	return nil
}
