package main

import (
	"bytes"
	"compress/zlib"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

const testPoster = "https://i129.fastpic.org/big/2026/test.jpg"

func compressPost(t *testing.T, text string) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zlib.NewWriter(&data)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestFirstPostImage(t *testing.T) {
	for _, tc := range []struct{ post, want string }{
		{"[b]Издание[/b]\n[IMG=right] http://i129.fastpic.org/big/2026/test.jpg [/IMG]", testPoster},
		{"[img]//i129.fastpic.org/big/2026/test.jpg[/img]", testPoster},
		{"[spoiler=Подборка][img]" + testPoster + "[/img]", ""},
		{"[img]https://unrelated.example/test.jpg[/img][img]" + testPoster + "[/img]", ""},
		{"[img=left]invalid [img]" + testPoster + "[/img]", ""},
	} {
		got, err := poster(compressPost(t, tc.post))
		if err != nil || got != tc.want {
			t.Errorf("poster(%q) = %q, %v", tc.post, got, err)
		}
	}
	if _, err := poster([]byte("not compressed")); err == nil {
		t.Fatal("damaged source accepted")
	}
}

func TestGenerateSnapshotAndUpdate(t *testing.T) {
	dir := t.TempDir()
	create := func(path, schema string) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite3", filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		return db
	}
	create("catalog", "CREATE VIRTUAL TABLE books USING fts4(title); INSERT INTO books(docid,title) VALUES(2,'two'),(10,'ten'),(3,'three'),(4,'four')")
	base := create("base", "CREATE TABLE contents(tid INTEGER PRIMARY KEY, cont BLOB)")
	first := compressPost(t, "[img]"+testPoster+"[/img]")
	if _, err := base.Exec("INSERT INTO contents VALUES(2,?1),(10,?1),(3,?1),(4,?1),(111,?1)", first); err != nil {
		t.Fatal(err)
	}
	update := create("update", "CREATE TABLE torrent(file_id INTEGER PRIMARY KEY,cont BLOB); CREATE TABLE del(id INTEGER); INSERT INTO del VALUES(4)")
	next := "https://i2.imageban.ru/out/new.jpg"
	if _, err := update.Exec("INSERT INTO torrent VALUES(3,?),(10,?)", compressPost(t, "[img]"+next+"[/img]"), compressPost(t, "Без обложки")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	catalog, full := filepath.Join(dir, "catalog"), filepath.Join(dir, "base")
	if err := generate(catalog, full, nil, &out); err != nil || !strings.HasPrefix(out.String(), "10\t") || strings.Contains(out.String(), "111\t") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := generate(catalog, full, []string{filepath.Join(dir, "update")}, &out); err != nil || out.String() != "2\t"+testPoster+"\n3\t"+next+"\n" {
		t.Fatal(out.String(), err)
	}
}
