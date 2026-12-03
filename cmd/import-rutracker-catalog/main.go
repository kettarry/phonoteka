// Command import-rutracker-catalog builds a local audiobook index from the published CSV archive.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"

	"gitlab.com/kettary/media-search/internal/source"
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
	count, err := build(ctx, *archive, *output)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Сохранено аудиокниг: %d\n", count)
}

func build(ctx context.Context, archive, output string) (int, error) {
	file, err := os.Stat(archive)
	if err != nil {
		return 0, err
	}
	if dest, err := os.Stat(output); err == nil && os.SameFile(file, dest) {
		return 0, fmt.Errorf("пути архива и индекса совпадают")
	}
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return 0, err
	}
	// The catalog publisher maps category 33 to "Аудиокниги" in category_info.csv.
	// Extract just that member to a private file. A failed tar must never publish a partial index.
	csv, err := os.CreateTemp("", "phonoteka-audiobooks-*.csv")
	if err != nil {
		return 0, err
	}
	defer os.Remove(csv.Name())
	defer csv.Close()
	bin, err := exec.LookPath("bsdtar")
	if err != nil {
		bin = "tar" // macOS ships libarchive's bsdtar as /usr/bin/tar.
	}
	cmd := exec.CommandContext(ctx, bin, "-xOf", archive, "--", "category_33.csv")
	cmd.Stdout = csv
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("не удалось извлечь category_33.csv через bsdtar: %w", err)
	}
	if _, err := csv.Seek(0, 0); err != nil {
		return 0, err
	}
	return source.ImportRuTrackerCatalog(ctx, output, csv)
}
