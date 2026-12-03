// Command import-rutracker-catalog builds a local audiobook index from the published CSV archive.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"gitlab.com/kettary/media-search/internal/catalogupdate"
)

func main() {
	archive := flag.String("archive", "", "путь к опубликованному архиву csv_YYYYMMDD.7z")
	output := flag.String("output", "", "путь к выходному индексу SQLite")
	flag.Parse()
	if *archive == "" || *output == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	count, err := catalogupdate.ImportLocal(ctx, *archive, *output)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Сохранено аудиокниг: %d\n", count)
}
