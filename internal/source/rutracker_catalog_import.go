package source

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ImportRuTrackerCatalog atomically builds the index from one or more category CSV streams.
// Each stream can contain multiple newline-terminated category files. The archive publisher's
// format is documented at https://github.com/andrew72ru/rutracker-yii2#data-format .
func ImportRuTrackerCatalog(ctx context.Context, path string, inputs ...io.Reader) (int, error) {
	return importRuTrackerCatalog(ctx, path, "", "", inputs)
}

func importRuTrackerCatalog(ctx context.Context, path, name, digest string, inputs []io.Reader) (int, error) {
	temp, err := os.CreateTemp(filepath.Dir(path), ".rutracker-*.sqlite")
	if err != nil {
		return 0, err
	}
	defer os.Remove(temp.Name())
	if err := temp.Close(); err != nil {
		return 0, err
	}
	count, err := buildRuTrackerCatalog(ctx, temp.Name(), name, digest, inputs)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return 0, err
	}
	return count, nil
}

func buildRuTrackerCatalog(ctx context.Context, path, name, digest string, inputs []io.Reader) (int, error) {
	db, err := openCatalog(path, "rw")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE VIRTUAL TABLE books USING fts4(title, size, words, notindexed=title, notindexed=size)`); err != nil {
		return 0, err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO books(docid,title,size,words) VALUES(?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	count := 0
	for _, input := range inputs {
		n, err := importCatalogCSV(ctx, insert, input)
		if err != nil {
			return 0, err
		}
		count += n
	}
	if count == 0 {
		return 0, errors.New("в каталоге нет раздач из разделов аудиокниг RuTracker")
	}
	if _, err = tx.ExecContext(ctx, "CREATE TABLE snapshot (name TEXT NOT NULL, sha256 TEXT NOT NULL)"); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO snapshot VALUES (?,?)", name, digest); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

func importCatalogCSV(ctx context.Context, insert *sql.Stmt, input io.Reader) (int, error) {
	buf := bufio.NewReader(input)
	if head, _ := buf.Peek(3); string(head) == "\uFEFF" {
		_, _ = buf.Discard(3)
	}
	reader := csv.NewReader(buf)
	reader.Comma = ';'
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return count, nil
		}
		if err != nil {
			return 0, err
		}
		// category_info.csv is the table of contents distributed alongside the categories.
		if len(row) == 3 && strings.HasPrefix(row[2], "category_") && strings.HasSuffix(row[2], ".csv") {
			continue
		}
		if len(row) != 7 {
			return 0, fmt.Errorf("неверное число полей в CSV по смещению %d", reader.InputOffset())
		}
		if !slices.Contains(ruForums, row[0]) {
			continue
		}
		title := strings.Join(strings.Fields(html.UnescapeString(row[4])), " ")
		id, idErr := strconv.ParseInt(row[2], 10, 64)
		size, sizeErr := strconv.ParseInt(row[5], 10, 64)
		if !utf8.ValidString(title) || title == "" || !topicNumber.MatchString(row[2]) || idErr != nil || id <= 0 || sizeErr != nil || size < 0 {
			return 0, fmt.Errorf("неверные данные аудиокниги по смещению %d", reader.InputOffset())
		}
		c := candidate{title: title}
		if catalogForeignLanguage.MatchString(row[1]+" "+title) || (!c.russian("", false) && !c.languageUnspecified("")) {
			continue
		}
		if _, err := insert.ExecContext(ctx, id, title, size, normalized(title)); err != nil {
			return 0, err
		}
		count++
	}
}
