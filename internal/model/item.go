package model

import (
	"context"
	"regexp"
)

var librivoxSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,255}$`)

func LibriVoxPage(id string) string {
	if !librivoxSlug.MatchString(id) {
		return ""
	}
	return "https://librivox.org/" + id + "/"
}

// Item holds the source recording and the display metadata for the local index.
type Item struct {
	// ListingOnly marks recordings verified from a listing while their detail page was unavailable.
	ListingOnly   bool                `json:"listing_only,omitempty"`
	ID            string              `json:"-"`
	Title         string              `json:"title"`
	Author        string              `json:"author,omitempty"`
	Authors       []string            `json:"authors,omitempty"`
	Readers       []string            `json:"readers,omitempty"`
	ReaderAliases map[string][]string `json:"reader_aliases,omitempty"`
	Size          *int64              `json:"size,omitempty"`
	SizeLabel     string              `json:"size_label,omitempty"`
	Duration      string              `json:"duration,omitempty"`
	Seeds         *int64              `json:"seeds,omitempty"`
	Observed      *float64            `json:"observed,omitempty"`
	CoverURL      string              `json:"cover_url,omitempty"`
	PageURL       string              `json:"page_url,omitempty"`
	HasTorrent    bool                `json:"has_torrent,omitempty"`
	Torrent       string              `json:"-"` // May contain credentials. Never write to the index.
	Direct        string              `json:"direct,omitempty"`
	Details       map[string]any      `json:"details,omitempty"`
}

type Adapter interface {
	Supports(kind string) bool
	Search(ctx context.Context, kind, query string, readers []string) ([]Item, []string, error)
	Download(ctx context.Context, token string) ([]byte, error)
}
