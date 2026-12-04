// Command import-rutracker-covers extracts lead illustrations from published Infotor databases.
package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kettarry/phonoteka/internal/model"
	_ "github.com/mattn/go-sqlite3"
)

// Later images in the description or inside spoilers can be illustrations of
// the contents. Consider only the first image, before any spoiler.
var firstTag = regexp.MustCompile(`(?i)\[(img|spoiler)(?:=[^\]]*)?\]`)
var imageValue = regexp.MustCompile(`(?i)^\s*([^\s\[\]<>]+)\s*\[/img\]`)

func poster(blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", nil
	}
	r, err := zlib.NewReader(bytes.NewReader(blob))
	if err != nil {
		return "", err
	}
	defer r.Close()
	const limit = 2 << 20
	post, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(post) > limit {
		return "", errors.New("повреждено или слишком велико описание раздачи")
	}
	tag := firstTag.FindSubmatchIndex(post)
	if tag == nil || !bytes.EqualFold(post[tag[2]:tag[3]], []byte("img")) {
		return "", nil
	}
	match := imageValue.FindSubmatch(post[tag[1]:])
	if match == nil {
		return "", nil
	}
	raw := string(match[1])
	switch {
	case strings.HasPrefix(raw, "//"):
		raw = "https:" + raw
	case strings.HasPrefix(raw, "http://"):
		raw = "https://" + strings.TrimPrefix(raw, "http://")
	}
	return model.PublicCoverURL("rutracker", raw), nil
}

func readOnlyPath(name string) (string, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	return u.String(), nil
}

func collect(catalog, input string, full bool, covers map[string]string) error {
	file, err := readOnlyPath(input)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("ATTACH DATABASE ? AS catalog", catalog); err != nil {
		return err
	}
	// The catalog is authoritative for audiobook membership at the snapshot date.
	query := "SELECT t.file_id, t.cont FROM main.torrent t JOIN catalog.books b ON b.docid=t.file_id"
	if full {
		query = "SELECT c.tid, c.cont FROM catalog.books b CROSS JOIN main.contents c WHERE c.tid=b.docid"
	}
	rows, err := db.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return err
		}
		image, err := poster(blob)
		if err != nil {
			return fmt.Errorf("раздача %s: %w", id, err)
		}
		if image == "" {
			delete(covers, id)
		} else {
			covers[id] = image
		}
	}
	if err := rows.Err(); err != nil || full {
		return err
	}
	removed, err := db.Query("SELECT id FROM main.del")
	if err != nil {
		return err
	}
	defer removed.Close()
	for removed.Next() {
		var id string
		if err := removed.Scan(&id); err != nil {
			return err
		}
		delete(covers, id)
	}
	return removed.Err()
}

func generate(catalog, full string, updates []string, out io.Writer) error {
	catalog, err := readOnlyPath(catalog)
	if err != nil {
		return err
	}
	covers := map[string]string{}
	if full != "" {
		if err := collect(catalog, full, true, covers); err != nil {
			return err
		}
	}
	for _, update := range updates {
		if err := collect(catalog, update, false, covers); err != nil {
			return err
		}
	}
	if len(covers) == 0 {
		return errors.New("в выбранных базах нет подходящих обложек аудиокниг")
	}
	rows := make([]string, 0, len(covers))
	for id, u := range covers {
		rows = append(rows, id+"\t"+u)
	}
	slices.Sort(rows)
	buf := bufio.NewWriter(out)
	for _, row := range rows {
		if _, err := fmt.Fprintln(buf, row); err != nil {
			return err
		}
	}
	return buf.Flush()
}

func main() {
	catalog := flag.String("catalog", "", "поисковый каталог Фонотеки на дату последнего снимка")
	full := flag.String("content", "", "полная база content.db3 издателя")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "import-rutracker-covers -catalog books.sqlite [-content content.db3] [upYYYYMMDD.db3 ...] > covers.tsv")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *catalog == "" || (*full == "" && flag.NArg() == 0) {
		flag.Usage()
		os.Exit(2)
	}
	if err := generate(*catalog, *full, flag.Args(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
