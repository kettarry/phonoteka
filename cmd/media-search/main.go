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

	"gitlab.com/kettary/media-search/internal/appservice"
	"gitlab.com/kettary/media-search/internal/httpapi"
)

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
	exe, err := os.Executable()
	if err != nil {
		return errors.New("Не удалось найти каталог приложения.")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	service, err := appservice.Open(ctx, *dir, filepath.Dir(exe), filepath.Join(filepath.Dir(exe), "tracker-login"))
	if err != nil {
		return err
	}
	defer service.Close()
	h := httpapi.WithService(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), service)
	addr := "http://" + ln.Addr().String()
	fmt.Println("Поиск аудиокниг:", addr)
	if !*quiet {
		if err := exec.Command("open", addr).Run(); err != nil {
			fmt.Println("Откройте показанный адрес в браузере.")
		}
	}
	server := http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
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
