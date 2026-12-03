package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"gitlab.com/kettary/media-search/internal/catalogupdate"
	"gitlab.com/kettary/media-search/internal/httpapi"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/search"
	"gitlab.com/kettary/media-search/internal/session"
	"gitlab.com/kettary/media-search/internal/source"
	"gitlab.com/kettary/media-search/internal/store"
)

type setupError string

func (e setupError) Error() string         { return string(e) }
func (e setupError) PublicMessage() string { return string(e) }

type catalogSearch func(context.Context, string, string, []string) ([]model.Item, []string, error)

type withCatalog struct {
	model.Adapter
	catalog       catalogSearch
	authenticated bool
}

func (a withCatalog) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.authenticated {
		return a.catalog(ctx, kind, query, readers)
	}
	items, notes, err := a.Adapter.Search(ctx, kind, query, readers)
	if err == nil || ctx.Err() != nil {
		return items, notes, err
	}
	extra, info, catalogErr := a.catalog(ctx, kind, query, readers)
	notes = append(notes, search.PublicMessage(err, "Прямой поиск на трекере недоступен."))
	notes = append(notes, info...)
	return append(items, extra...), notes, catalogErr
}

func adapters(sessions *session.Manager, profile, bundle string) httpapi.Factory {
	lv, rt := source.NewLibriVox(), source.NewRuTor()

	return func(ctx context.Context, id string) (model.Adapter, error) {
		switch id {
		case "librivox":
			return lv, nil
		case "rutor":
			return rt, nil
		case "kinozal", "rutracker", store.DirectNNM:
			base := &http.Client{Timeout: 9 * time.Second}
			saved, statusErr := sessions.Status(ctx, id)
			client := base
			if statusErr == nil {
				var err error
				client, err = sessions.Client(ctx, id, base)
				if err != nil {
					statusErr = err
					client = base
				}
			}
			switch id {
			case "kinozal":
				site := source.NewKinozal(client)
				return withCatalog{site, site.SearchCatalog, saved && statusErr == nil}, nil
			case "rutracker":
				catalog := source.NewRuTrackerCatalog(catalogupdate.ActivePath(ctx, profile, bundle))
				return withCatalog{source.NewRuTracker(client), catalog.Search, saved && statusErr == nil}, nil
			default:
				if statusErr != nil {
					return nil, setupError("Не удалось открыть сессию. Проверьте вход в настройках источника.")
				}
				return source.NewNNMClubWithClient(client), nil
			}
		default:
			return nil, setupError("Источник недоступен.")
		}
	}
}
func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("Не удалось определить домашний каталог.")
	}
	port := flag.Int("port", 8768, "Порт локального приложения")
	dir := flag.String("data-dir", filepath.Join(home, "Library", "Application Support", "Фонотека"), "Каталог настроек и индекса")
	quiet := flag.Bool("no-browser", false, "Не открывать браузер")
	flag.Parse()
	syscall.Umask(0077)
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		return errors.New("Не удалось открыть локальный порт. Проверьте номер порта и не запущена ли Фонотека.")
	}
	defer ln.Close()
	prefs, err := store.OpenPreferences(*dir)
	if err != nil {
		return errors.New("Не удалось открыть настройки. Проверьте каталог данных.")
	}
	index, err := store.OpenIndex(*dir)
	if err != nil {
		return errors.New("Не удалось открыть индекс аудиокниг.")
	}
	defer index.Close()
	exe, err := os.Executable()
	if err != nil {
		return errors.New("Не удалось найти каталог приложения.")
	}
	manager := session.New(*dir, filepath.Join(filepath.Dir(exe), "tracker-login"))
	h := httpapi.New(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), prefs, search.New(index), adapters(manager, *dir, filepath.Dir(exe)), manager)
	addr := "http://" + ln.Addr().String()
	fmt.Println("Поиск аудиокниг:", addr)
	if !*quiet {
		if err := exec.Command("open", addr).Run(); err != nil {
			fmt.Println("Откройте показанный адрес в браузере.")
		}
	}
	server := http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	updated := make(chan struct{})
	go func() {
		defer close(updated)
		catalogupdate.Run(ctx, *dir, filepath.Dir(exe), func() bool {
			for _, src := range prefs.Get().Sources {
				if src.ID == "rutracker" {
					return src.Enabled
				}
			}
			return false
		})
	}()
	defer func() { stop(); <-updated }()
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
func main() {
	if err := run(); err != nil {
		log.SetFlags(0)
		log.Fatal(err)
	}
}
