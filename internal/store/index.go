package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"gitlab.com/kettary/media-search/internal/model"
)

type Index struct{ db *sql.DB }

const retention = 90 * 24 * time.Hour

func OpenIndex(dir string) (*Index, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "index.sqlite"))
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_busy_timeout=10000"}
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS items (source TEXT,kind TEXT,id TEXT,body TEXT,updated REAL,PRIMARY KEY(source,kind,id))")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Index{db}, nil
}
func (i *Index) Close() error { return i.db.Close() }
func (i *Index) Cached(ctx context.Context, source, kind string, now time.Time) ([]model.Item, error) {
	rows, err := i.db.QueryContext(ctx, "SELECT id,body FROM items WHERE source=? AND kind=? AND updated>=? ORDER BY updated DESC,id", source, kind, now.Add(-retention).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []model.Item
	for rows.Next() {
		var item model.Item
		var data []byte
		if err := rows.Scan(&item.ID, &data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (i *Index) Save(ctx context.Context, source, kind string, items []model.Item, now time.Time) error {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cutoff := now.Add(-retention).Unix()
	for _, item := range items {
		body, err := json.Marshal(item)
		if err != nil {
			return err
		}
		// A catalog row can refresh another catalog row. Keep the last complete
		// card, including its original retention deadline, until a fresh card arrives.
		const upsert = `INSERT INTO items(source,kind,id,body,updated) VALUES(?,?,?,?,?)
			ON CONFLICT(source,kind,id) DO UPDATE SET body=excluded.body, updated=excluded.updated
			WHERE NOT ? OR items.updated<? OR json_extract(items.body,'$.listing_only')=1`
		if _, err = tx.ExecContext(ctx, upsert, source, kind, item.ID, string(body), now.Unix(), item.ListingOnly, cutoff); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM items WHERE updated<?", cutoff); err != nil {
		return err
	}
	return tx.Commit()
}
