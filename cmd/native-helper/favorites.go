package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kettarry/phonoteka/internal/model"
	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/store"
)

// Between launches keep the source's public file reference, never a service
// handle, redirect ticket, URL query, cookie, or download destination.
type favorite struct {
	Book     recording `json:"book"`
	Audio    string    `json:"audio,omitempty"`
	Torrent  string    `json:"torrent,omitempty"`
	LookupID string    `json:"lookupId,omitempty"`
}

var (
	attachmentNumber = regexp.MustCompile(`^[0-9]{1,16}$`)
	// Archive.org's compress endpoint encodes these options in the path itself.
	archiveZIP = regexp.MustCompile(`^/compress/[A-Za-z0-9._-]+/formats=[A-Za-z0-9 _.-]+&file=/[^/?#=&]+[.]zip$`)
)

const maxFavoriteBody = (2 << 20) - 1024 // Leave room for the IPC envelope and addedAt.

func publicArchiveFile(raw string, extensions ...string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "archive.org" && u.Host != "www.archive.org") ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (!strings.HasPrefix(u.Path, "/download/") && !archiveZIP.MatchString(u.Path)) ||
		u.Path != path.Clean(u.Path) {
		return ""
	}
	for _, ext := range extensions {
		if strings.EqualFold(path.Ext(u.Path), ext) {
			return raw
		}
	}
	return ""
}

func newFavorite(source string, found search.Recording, row recording) favorite {
	row.Source, row.Matched = source, nil
	row.Filename, row.TorrentFilename = "", ""
	f := favorite{Book: row}
	if row.Candidate {
		return f
	}
	switch source {
	case "librivox":
		f.Audio = publicArchiveFile(found.Direct, ".zip", ".m4b")
		f.Torrent = publicArchiveFile(found.TorrentToken, ".torrent")
	case "rutor", "rutracker", "kinozal":
		// These sources download by public topic ID. An indexed result may
		// have lost its transient search handle but it still has the same ID.
		if (found.Download != "" || row.RequiresLogin) && attachmentNumber.MatchString(found.SourceItemID) {
			f.Torrent = found.SourceItemID
		}
	case store.DirectNNM:
		// The attachment and topic IDs are different. A signed bulk URL is
		// issued at download time and must never be treated as that ID.
		if attachmentNumber.MatchString(found.TorrentToken) {
			f.Torrent = found.TorrentToken
		}
	}
	// The search index deliberately omits torrent tokens. The adapter can
	// restore them later from a matching recording on its original source.
	if (source == "librivox" || source == store.DirectNNM) && found.Cached && found.Download != "" &&
		found.TorrentToken == "" && search.ReleasePage(source, found.SourceItemID, "") != "" {
		f.LookupID = found.SourceItemID
	}
	if f.Audio != "" {
		u, _ := url.Parse(f.Audio)
		f.Book.Filename = filename(row.Title, strings.ToLower(path.Ext(u.Path)))
	}
	if f.Torrent != "" || f.LookupID != "" {
		name := filename(row.Title, ".torrent")
		if f.Book.Filename == "" {
			f.Book.Filename = name
		} else {
			f.Book.TorrentFilename = name
		}
	}
	return f
}

func (f favorite) action() download {
	d := download{source: f.Book.Source, address: f.Audio, publicToken: f.Torrent, lookupID: f.LookupID, title: f.Book.Title}
	if f.Book.RequiresLogin {
		d.topic, d.publicToken = f.Torrent, ""
	}
	return d
}

var (
	errFavorites = errors.New("Не удалось прочитать или изменить избранное. Проверьте доступ к профилю и свободное место.")
	errNotFound  = errors.New("Запись отсутствует в избранном.")
)

type favoritesDB struct {
	profile string
	mu      sync.Mutex
	db      *sql.DB
}

// Leave initialization retryable: the profile may temporarily be unavailable.
func (f *favoritesDB) database(ctx context.Context) (*sql.DB, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.db != nil {
		return f.db, nil
	}
	dsn := ":memory:"
	if f.profile != "" {
		if err := os.MkdirAll(f.profile, 0700); err != nil {
			return nil, errFavorites
		}
		u := url.URL{Scheme: "file", Path: filepath.Join(f.profile, "favorites.sqlite"), RawQuery: "_busy_timeout=10000"}
		dsn = u.String()
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, errFavorites
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS favorites (
  id TEXT PRIMARY KEY NOT NULL, added_ms INTEGER NOT NULL, body BLOB NOT NULL)`); err != nil {
		db.Close()
		return nil, errFavorites
	}
	f.db = db
	return db, nil
}

func (f *favoritesDB) close() {
	if f.db != nil {
		f.db.Close()
	}
}

func decodeFavorite(row interface{ Scan(...any) error }) (favorite, error) {
	var saved favorite
	var milliseconds int64
	var body []byte
	err := row.Scan(&milliseconds, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return saved, errNotFound
	}
	if err != nil || len(body) > maxFavoriteBody || json.Unmarshal(body, &saved) != nil || saved.Book.ID == "" || saved.Book.Title == "" {
		return favorite{}, errFavorites
	}
	saved.Book.CoverURL = model.PublicCoverURL(saved.Book.Source, saved.Book.CoverURL)
	saved.Book.AddedAt = float64(milliseconds) / 1000
	return saved, nil
}

func (f *favoritesDB) get(ctx context.Context, id string) (favorite, error) {
	db, err := f.database(ctx)
	if err != nil {
		return favorite{}, err
	}
	return decodeFavorite(db.QueryRowContext(ctx, "SELECT added_ms,body FROM favorites WHERE id=?", id))
}

func (f *favoritesDB) add(ctx context.Context, id string, value *favorite) (recording, error) {
	if value == nil {
		saved, err := f.get(ctx, id)
		if errors.Is(err, errNotFound) {
			return recording{}, errors.New("Запись больше недоступна в выдаче. Повторите поиск, чтобы добавить её в избранное.")
		}
		return saved.Book, err
	}
	db, err := f.database(ctx)
	if err != nil {
		return recording{}, err
	}
	body, err := json.Marshal(value)
	if len(body) > maxFavoriteBody {
		return recording{}, errors.New("Запись слишком велика для сохранения в избранное.")
	}
	if err != nil {
		return recording{}, errFavorites
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return recording{}, errFavorites
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO favorites(id,added_ms,body) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", id, time.Now().UnixMilli(), body); err != nil {
		return recording{}, errFavorites
	}
	valueRead, err := decodeFavorite(tx.QueryRowContext(ctx, "SELECT added_ms,body FROM favorites WHERE id=?", id))
	if err != nil || tx.Commit() != nil {
		return recording{}, errFavorites
	}
	return valueRead.Book, nil
}

func (f *favoritesDB) remove(ctx context.Context, id string) error {
	db, err := f.database(ctx)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM favorites WHERE id=?", id); err != nil {
		return errFavorites
	}
	return nil
}

func (f *favoritesDB) each(ctx context.Context, emit func(recording)) error {
	db, err := f.database(ctx)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, "SELECT added_ms,body FROM favorites ORDER BY added_ms DESC,id")
	if err != nil {
		return errFavorites
	}
	defer rows.Close()
	for rows.Next() {
		book, err := decodeFavorite(rows)
		if err != nil {
			return err
		}
		emit(book.Book)
	}
	if rows.Err() != nil {
		return errFavorites
	}
	return nil
}
