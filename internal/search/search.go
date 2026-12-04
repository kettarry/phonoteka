// Package search combines source results with recording metadata from the local index.
package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"gitlab.com/kettary/media-search/internal/model"
	"gitlab.com/kettary/media-search/internal/store"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Recording struct {
	// Native metadata is kept out of the existing HTTP response.
	Authors      []string `json:"-"` // Credited authors, kept separately when provided by the source.
	SourceItemID string   `json:"-"`
	TorrentToken string   `json:"-"` // May be sensitive. Native favorites only keep validated public references.
	Observed     *float64 `json:"-"`
	Origin       string   `json:"-"`

	Kind      string         `json:"kind"`
	Title     string         `json:"title"`
	Author    string         `json:"author"`
	Readers   []string       `json:"readers"`
	Matched   []string       `json:"matched"`
	Size      *int64         `json:"size"`
	SizeLabel string         `json:"size_label"`
	Duration  string         `json:"duration"`
	ReleaseID string         `json:"release_id,omitempty"`
	PageURL   string         `json:"page_url,omitempty"`
	Download  string         `json:"download"`
	Direct    string         `json:"direct"`
	State     string         `json:"state"`
	Status    string         `json:"status"`
	Seeds     *int64         `json:"seeds"`
	Cached    bool           `json:"cached"`
	Details   map[string]any `json:"details"`
}
type Result struct {
	Candidates []Recording `json:"candidates,omitempty"`
	Items      []Recording `json:"items"`
	Notes      []string    `json:"notes"`
	Failed     bool        `json:"failed"`
	ManualURL  string      `json:"manual_url,omitempty"`
}
type action struct {
	source, kind, id, title, token string
	expires                        time.Time
}
type Library struct {
	index       *store.Index
	mu          sync.Mutex
	actions     map[string]action
	nextCleanup time.Time
}

func New(index *store.Index) *Library {
	return &Library{index: index, actions: make(map[string]action)}
}
func words(s string) []string {
	return strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(s), "ё", "е"), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}
func containsWords(text, query string) bool {
	tokens := words(text)
	for _, q := range words(query) {
		if !slices.Contains(tokens, q) {
			return false
		}
	}
	return true
}
func readerMatches(item model.Item, requested []string) ([]string, int) {
	names := map[string]bool{}
	matches := 0
	for _, req := range requested {
		found := false
		if len(words(req)) == 0 {
			continue
		}
		for _, reader := range item.Readers {
			match := containsWords(reader, req)
			for _, alias := range item.ReaderAliases[reader] {
				match = match || containsWords(alias, req)
			}
			if match {
				names[reader] = true
				found = true
			}
		}
		if found {
			matches++
		}
	}
	out := make([]string, 0, len(names))
	for k := range names {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, matches
}
func seedStatus(seeds *int64, observed *float64, now time.Time) (string, string) {
	if seeds == nil {
		return "unknown", "Нет данных о сидах"
	}
	seconds := float64(now.UnixMicro()) / 1e6
	if observed == nil || *observed > seconds {
		return "unknown-age", fmt.Sprintf("Сидов: %d · давность неизвестна", *seeds)
	}
	minutes := int64((seconds - *observed) / 60)
	state := "live"
	if minutes >= 30 {
		state = "old"
	} else if *seeds == 0 {
		state = "zero"
	}
	age := fmt.Sprintf("%d мин назад", minutes)
	if minutes >= 60 {
		age = fmt.Sprintf("%d ч назад", minutes/60)
	}
	return state, fmt.Sprintf("Сидов: %d · %s", *seeds, age)
}

var durationTag = regexp.MustCompile(`(?i)</?[a-z][^>]*>`)

var librivoxSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,255}$`)
var releaseID = regexp.MustCompile(`^[0-9]{1,16}$`)

// ReleasePage uses the public topic ID. A download token may refer to a
// different attachment or carry account information.
func ReleasePage(source, id, listedURL string) string {
	if source == "librivox" && librivoxSlug.MatchString(id) {
		return "https://librivox.org/" + id + "/"
	}
	if !releaseID.MatchString(id) {
		return ""
	}
	switch source {
	case "kinozal":
		return "https://kinozal.me/details.php?id=" + id
	case "rutracker":
		return "https://rutracker.org/forum/viewtopic.php?t=" + id
	case store.DirectNNM:
		return "https://nnmclub.to/forum/viewtopic.php?t=" + id
	case "rutor":
		path := "/torrent/" + id
		if listedURL == "" {
			return "https://rutor.info" + path
		}
		u, err := url.Parse(listedURL)
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "rutor.is" && u.Host != "rutor.info") {
			return ""
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(u.Path, "\x00\r\n\\") {
			return ""
		}
		if u.Path != path && u.Path != path+"/" {
			slug, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), path+"/")
			if !ok || slug == "." || slug == ".." || strings.Contains(slug, "/") {
				return ""
			}
		}
		return u.String()
	default:
		return ""
	}
}

func archive(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "https" && u.User == nil && (u.Hostname() == "archive.org" || strings.HasSuffix(u.Hostname(), ".archive.org")) {
		return raw
	}
	return ""
}
func PublicMessage(err error, fallback string) string {
	var e interface{ PublicMessage() string }
	if errors.As(err, &e) {
		return e.PublicMessage()
	}
	return fallback
}
func (l *Library) Find(ctx context.Context, source string, a model.Adapter, kind, query string, readers []string, mode string) (Result, error) {
	result := Result{Items: []Recording{}, Notes: []string{}}
	if !a.Supports(kind) {
		return result, nil
	}
	fresh, notes, err := a.Search(ctx, kind, query, readers)
	result.Notes = append(result.Notes, notes...)
	if err != nil {
		result.Failed = true
		result.Notes = append(result.Notes, PublicMessage(err, "Источник не ответил. Проверьте подключение и повторите поиск."))
	}
	now := time.Now()
	savedCards := make(map[string]*model.Item)
	var candidates []model.Item
	confirmed := make([]model.Item, 0, len(fresh))
	candidateIDs := map[string]bool{}
	for i := range fresh {
		if fresh[i].Details["language_unverified"] == true {
			candidates = append(candidates, fresh[i])
			candidateIDs[fresh[i].ID] = true
			continue
		}
		if fresh[i].ListingOnly {
			savedCards[fresh[i].ID] = nil
		}
		fresh[i].HasTorrent = fresh[i].Torrent != ""
		fresh[i].Direct = archive(fresh[i].Direct)
		fresh[i].PageURL = ReleasePage(source, fresh[i].ID, fresh[i].PageURL)
		confirmed = append(confirmed, fresh[i])
	}
	if err := l.index.Save(ctx, source, kind, confirmed, now); err != nil {
		return result, err
	}
	var cached []model.Item
	useCache := len(readers) > 0 || result.Failed
	if useCache || len(candidates) > 0 {
		cached, err = l.index.Cached(ctx, source, kind, now)
		if err != nil {
			return result, err
		}
	}
	for i := range cached {
		card := &cached[i]
		if _, needed := savedCards[card.ID]; needed && !card.ListingOnly {
			savedCards[card.ID] = card
		}
	}
	seen := map[string]bool{}
	for i, group := range [][]model.Item{confirmed, cached, candidates} {
		for _, item := range group {
			if seen[item.ID] {
				continue
			}
			if i == 1 && ((!useCache && !candidateIDs[item.ID]) || !containsWords(item.Title+" "+item.Author, query)) {
				continue
			}
			fromCache := i == 1
			if card := savedCards[item.ID]; !fromCache && card != nil {
				token, page := item.Torrent, item.PageURL
				item, fromCache = *card, true
				if page != "" {
					item.PageURL = page
				}
				if token != "" {
					item.Torrent, item.HasTorrent = token, true
				}
			}
			matched, n := readerMatches(item, readers)
			if len(readers) > 0 && (n == 0 || mode == "all" && n != len(readers)) {
				continue
			}
			// Old RuTor entries could contain a disc time and trailing HTML.
			// Only a fresh card can establish the duration of the entire release.
			if fromCache && source == "rutor" && durationTag.MatchString(item.Duration) {
				item.Duration = ""
			}
			state, status := seedStatus(item.Seeds, item.Observed, now)
			r := Recording{Kind: kind, Title: item.Title, Author: item.Author, Readers: item.Readers, Matched: matched, Size: item.Size, SizeLabel: item.SizeLabel, Duration: item.Duration, Direct: archive(item.Direct), State: state, Status: status, Seeds: item.Seeds, Cached: fromCache, Details: item.Details}
			r.SourceItemID, r.Observed, r.Authors = item.ID, item.Observed, item.Authors
			switch {
			case fromCache:
				r.Origin = "index"
			case item.Details["origin"] == "catalog":
				r.Origin = "catalog"
			default:
				r.Origin = "site"
			}
			r.PageURL = ReleasePage(source, item.ID, item.PageURL)
			if r.PageURL != "" {
				r.ReleaseID = item.ID
			}
			if r.Readers == nil {
				r.Readers = []string{}
			}
			if r.Details == nil {
				r.Details = map[string]any{}
			}
			if source == "librivox" && r.SizeLabel == "" {
				r.SizeLabel = "ZIP"
			}
			seen[item.ID] = true
			if i == 2 {
				r.Direct = ""
				result.Candidates = append(result.Candidates, r)
				continue
			}
			if item.HasTorrent {
				r.Download = l.remember(source, kind, item, now)
				r.TorrentToken = item.Torrent
			}
			result.Items = append(result.Items, r)
		}
	}
	return result, nil
}
func (l *Library) remember(source, kind string, item model.Item, now time.Time) string {
	hash := sha256.Sum256([]byte(strings.Join([]string{source, kind, item.ID}, "\x00")))
	handle := hex.EncodeToString(hash[:])
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextCleanup) {
		for id, entry := range l.actions {
			if !now.Before(entry.expires) {
				delete(l.actions, id)
			}
		}
		l.nextCleanup = now.Add(time.Hour)
	}
	if current, ok := l.actions[handle]; !ok || item.Torrent != "" || !now.Before(current.expires) {
		l.actions[handle] = action{source, kind, item.ID, item.Title, item.Torrent, now.Add(24 * time.Hour)}
	}
	return handle
}

var ErrRefresh = errors.New("Ссылка устарела. Повторите поиск, чтобы скачать раздачу.")

func (l *Library) Download(ctx context.Context, handle string, adapter func(string) model.Adapter) (string, []byte, error) {
	l.mu.Lock()
	act, ok := l.actions[handle]
	l.mu.Unlock()
	if !ok || time.Now().After(act.expires) {
		return "", nil, ErrRefresh
	}
	a := adapter(act.source)
	if a == nil {
		return "", nil, ErrRefresh
	}
	return DownloadRecording(ctx, a, act.kind, act.id, act.title, act.token)
}

// DownloadRecording restores a missing download reference only from a new,
// confirmed result with the same source ID. Private references stay in memory.
func DownloadRecording(ctx context.Context, a model.Adapter, kind, id, title, token string) (string, []byte, error) {
	if token == "" {
		items, _, err := a.Search(ctx, kind, title, nil)
		for _, item := range items {
			if item.ID == id && item.Details["language_unverified"] != true && item.Torrent != "" {
				token = item.Torrent
				break
			}
		}
		if token == "" {
			if err != nil {
				return "", nil, err
			}
			return "", nil, ErrRefresh
		}
	}
	data, err := a.Download(ctx, token)
	return title, data, err
}
