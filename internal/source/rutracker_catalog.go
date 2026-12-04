package source

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kettarry/phonoteka/internal/model"
	_ "github.com/mattn/go-sqlite3"
)

// RuTrackerCatalog searches a local snapshot of published release titles.
type RuTrackerCatalog struct{ path string }

func NewRuTrackerCatalog(path string) *RuTrackerCatalog {
	return &RuTrackerCatalog{path: path}
}

func (*RuTrackerCatalog) Supports(kind string) bool { return kind == "audiobook" }

func (*RuTrackerCatalog) Download(context.Context, string) ([]byte, error) {
	return nil, publicError("Торрент-файл можно скачать на странице раздачи.")
}

func openCatalog(path, mode string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=" + mode}
	return sql.Open("sqlite3", u.String())
}

// RuTrackerCatalogVersion reads the identity committed with the searchable rows.
func RuTrackerCatalogVersion(ctx context.Context, path string) (name, digest string, err error) {
	db, err := openCatalog(path, "ro")
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, "SELECT name,sha256 FROM snapshot LIMIT 1").Scan(&name, &digest)
	return name, digest, err
}

func catalogWords(term string) string {
	words := strings.Fields(normalized(term))
	for i, word := range words {
		// normalized only emits letters and digits. Quoting also escapes FTS operators.
		words[i] = `"` + word + `"`
	}
	return strings.Join(words, " AND ")
}

func catalogMatch(query string, readers []string) string {
	q := catalogWords(query)
	names := make([]string, 0, len(readers))
	for _, reader := range readers {
		if name := catalogWords(reader); name != "" {
			names = append(names, "("+name+")")
		}
	}
	if len(names) == 0 {
		return q
	}
	anyReader := "(" + strings.Join(names, " OR ") + ")"
	if q == "" {
		return anyReader
	}
	return "(" + q + ") AND " + anyReader
}

var (
	catalogAudioFormat     = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:mp3|m4[ab]|flac|ogg|aac|wav|opus|wma|kbps|кбит)(?:$|[^\pL\pN])`)
	catalogName            = regexp.MustCompile(`^[\p{Lu}][\pL.-]*(?:\s+[\p{Lu}][\pL.-]*){1,2}$`)
	catalogReaderLabel     = regexp.MustCompile(`(?i)^(?:` + labels["reader"] + `)\s*[:–-]?\s+`)
	catalogForeignLanguage = regexp.MustCompile(`(?i)(?:^|[^\pL])на\s+(?:английском|украинском|немецком|французском|испанском|польском|итальянском|иностранных)\s+язык`)
)

// RuTracker titles commonly end in "[Surname Name, year, MP3]".
func catalogReaders(title string) []string {
	var names []string
	for _, tag := range tags.FindAllStringSubmatch(title, -1) {
		label := catalogReaderLabel.FindString(tag[1])
		if label == "" && !catalogAudioFormat.MatchString(tag[1]) {
			continue
		}
		credit := strings.TrimSpace(strings.TrimPrefix(tag[1], label))
		for _, raw := range separator.Split(credit, -1) {
			name := strings.TrimSpace(raw)
			if !catalogName.MatchString(name) {
				break
			}
			names = addUnique(names, name)
		}
	}
	return names
}

func catalogReaderMatchCount(names, readers []string) int {
	matches := 0
	for _, reader := range readers {
		terms := strings.Fields(normalized(reader))
		if slices.ContainsFunc(names, func(name string) bool { return containsCatalogWords(name, terms) }) {
			matches++
		}
	}
	return matches
}

func catalogReaderMatches(names, readers []string) bool {
	return len(readers) == 0 || catalogReaderMatchCount(names, readers) > 0
}

func (a *RuTrackerCatalog) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	match := catalogMatch(query, readers)
	if match == "" {
		return nil, nil, nil
	}
	db, err := openCatalog(a.path, "ro")
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT docid, title, size FROM books WHERE words MATCH ? ORDER BY docid DESC`, match)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, publicError("Не удалось открыть локальный каталог RuTracker. При первом запуске Фонотека загружает его в фоне. Повторите поиск позже.")
	}
	defer rows.Close()
	notes := []string{"Результаты из архивного каталога RuTracker. Текущее число сидов неизвестно."}
	// Library.Find applies the requested any/all mode after Search. Reserve the first
	// places for joint recordings even when more recent solo recordings fill the limit.
	const limit = 100
	var complete, partial []model.Item
	total := 0
	for rows.Next() {
		var item model.Item
		if err := rows.Scan(&item.ID, &item.Title, &item.Size); err != nil {
			return nil, nil, err
		}
		item.Readers = catalogReaders(item.Title)
		// Publisher convention: "Surname Given - Title [credits]".
		if author, title, ok := strings.Cut(item.Title, " - "); ok && title != "" && catalogName.MatchString(author) {
			item.Author = author
		}
		matches := catalogReaderMatchCount(item.Readers, readers)
		if len(readers) > 0 && matches == 0 {
			continue
		}
		total++
		if len(complete) == limit {
			break
		}
		all := matches == len(readers)
		if !all && len(partial) == limit {
			continue
		}
		item.ListingOnly = true
		item.CoverURL = archivedRuTrackerCover(item.ID)
		item.PageURL = "https://rutracker.org/forum/viewtopic.php?t=" + item.ID
		if !(candidate{title: item.Title}).russian("", false) {
			item.Details = map[string]any{"language_unverified": true}
		}
		if all {
			complete = append(complete, item)
		} else {
			partial = append(partial, item)
		}
	}
	if total > limit {
		notes = append(notes, "Из каталога отобраны 100 раздач. Уточните запрос, чтобы сузить выдачу.")
	}
	available := min(limit-len(complete), len(partial))
	return append(complete, partial[:available]...), notes, rows.Err()
}
