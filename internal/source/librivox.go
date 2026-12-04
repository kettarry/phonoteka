package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
)

const bookLimit = 30

type LibriVox struct{ bookSource }

func NewLibriVox() *LibriVox {
	c := newClient(10 * time.Second)
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		domain := "archive.org"
		if allowedURL(via[0].URL.String(), "librivox.org") {
			domain = "librivox.org"
		}
		if len(via) >= 10 || !allowedURL(r.URL.String(), domain) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &LibriVox{bookSource{c}}
}

var (
	romanMap = func() map[rune]string {
		m := map[rune]string{}
		letters := []rune("абвгдеёжзийклмнопрстуфхцчшщъыьэюя")
		for i, v := range strings.Split("a b v g d e e zh z i y k l m n o p r s t u f kh ts ch sh shch  y  e yu ya", " ") {
			m[letters[i]] = v
		}
		return m
	}()
	pagination      = regexp.MustCompile(`data-page_number=["']([0-9]+)["']`)
	authorDates     = regexp.MustCompile(`\s*\([^()]*[0-9][^()]*\)\s*$`)
	readerHref      = regexp.MustCompile(`^https://librivox\.org/reader/[0-9]+/?$`)
	catalogLanguage = regexp.MustCompile(`(?i)^Language:\s*Russian$`)
)

func roman(s string) string {
	var b strings.Builder
	for _, r := range strings.ReplaceAll(strings.ToLower(s), "ий", "y") {
		if v, ok := romanMap[r]; ok {
			b.WriteString(v)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func readerTerms(name string) []string {
	words := wordRE.FindAllString(strings.ToLower(name), -1)
	slices.SortStableFunc(words, func(a, b string) int { return utf8.RuneCountInString(b) - utf8.RuneCountInString(a) })
	var terms []string
	var count int
	for _, s := range words {
		if slices.Contains(terms, s) {
			continue
		}
		terms = addUnique(terms, s)
		terms = addUnique(terms, roman(s))
		count++
		if count == 2 {
			break
		}
	}
	return terms
}
func aliasMatches(name, credit string) bool {
	words := wordRE.FindAllString(roman(name), -1)
	if len(words) == 0 {
		return false
	}
	other := wordRE.FindAllString(roman(credit), -1)
	for _, w := range words {
		if !slices.Contains(other, w) {
			return false
		}
	}
	return true
}

type catalogTerm struct{ field, value string }
type catalogHits struct {
	urls     []string
	rejected int
	limited  bool
	err      error
}

func (a *LibriVox) catalog(ctx context.Context, term catalogTerm) catalogHits {
	var hits catalogHits
	for page := 1; page <= 3; page++ {
		if err := ctx.Err(); err != nil {
			hits.err = err
			break
		}
		params := url.Values{"recorded_language": {"54"}, "status": {"complete"}, "search_form": {"advanced"}, "title": {""}, "author": {""}, "reader": {""}, "keywords": {""}, "genre_id": {""}, "q": {""}, "sort_order": {"catalog_date"}, "search_page": {strconv.Itoa(page)}}
		params.Set(term.field, term.value)
		b, _, e := read(ctx, a.client, "https://librivox.org/advanced_search?"+params.Encode(), 3<<20)
		if e != nil {
			hits.err = e
			break
		}
		var reply struct{ Status, Results, Pagination string }
		if e := json.Unmarshal(b, &reply); e != nil || reply.Status != "SUCCESS" {
			hits.err = publicError("LibriVox не вернул результаты поиска.")
			break
		}
		if s := strings.TrimSpace(reply.Results); s == "No results found" || s == "No results" {
			break
		}
		list := elements(parseHTML(reply.Results), "li")
		if len(list) == 0 {
			hits.err = publicError("LibriVox вернул неизвестный формат выдачи.")
			break
		}
		for _, li := range list {
			lang := ""
			for _, p := range elements(li, "p") {
				if hasClass(p, "book-meta") {
					parts := strings.Split(nodeText(p), "|")
					lang = strings.TrimSpace(parts[len(parts)-1])
					break
				}
			}
			if !strings.EqualFold(lang, "Russian") {
				hits.rejected++
				continue
			}
			for _, anchor := range elements(li, "a") {
				if hasClass(anchor, "book-cover") {
					if href := attr(anchor, "href"); allowedURL(href, "librivox.org") {
						hits.urls = append(hits.urls, href)
					}
					break
				}
			}
		}
		more := false
		for _, p := range pagination.FindAllStringSubmatch(reply.Pagination, -1) {
			n, _ := strconv.Atoi(p[1])
			if n > page {
				more = true
				break
			}
		}
		if !more {
			break
		}
		if page == 3 || len(hits.urls) >= bookLimit {
			hits.limited = true
			break
		}
	}
	return hits
}
func archiveLink(n *html.Node, suffix string) string {
	for _, a := range elements(n, "a") {
		raw := attr(a, "href")
		if !allowedURL(raw, "archive.org") {
			continue
		}
		u, _ := url.Parse(raw)
		if strings.HasSuffix(strings.ToLower(u.Path), suffix) {
			return u.String()
		}
	}
	return ""
}

type bookCard struct {
	item     model.Item
	rejected bool
	err      error
}

func (a *LibriVox) book(ctx context.Context, address string, requested []string) bookCard {
	if err := ctx.Err(); err != nil {
		return bookCard{err: err}
	}
	data, _, e := read(ctx, a.client, address, 3<<20)
	if e != nil {
		return bookCard{err: e}
	}
	root := parseHTML(string(data))
	var item model.Item
	russian, recognized := false, false
	for _, p := range elements(root, "p") {
		if hasClass(p, "book-page-genre") {
			recognized = true
			russian = russian || catalogLanguage.MatchString(nodeText(p))
		}
		if hasClass(p, "book-page-author") {
			for _, anchor := range elements(p, "a") {
				if name := strings.TrimSpace(authorDates.ReplaceAllString(nodeText(anchor), "")); name != "" {
					item.Authors = addUnique(item.Authors, name)
				}
			}
		}
	}
	if !recognized {
		return bookCard{err: publicError("Не удалось распознать карточку LibriVox.")}
	}
	if !russian {
		return bookCard{rejected: true}
	}
	for _, h := range elements(root, "h1") {
		if s := nodeText(h); s != "" {
			item.Title = s
		}
	}
	if item.Title == "" {
		return bookCard{err: publicError("В карточке LibriVox пропало название.")}
	}
	fields := map[string]*html.Node{}
	for _, dl := range elements(root, "dl") {
		var key string
		for n := dl.FirstChild; n != nil; n = n.NextSibling {
			switch n.Data {
			case "dt":
				key = strings.TrimRight(strings.ToLower(nodeText(n)), ":")
			case "dd":
				fields[key] = n
			}
		}
	}
	u, _ := url.Parse(address)
	item.ID = strings.Trim(u.Path, "/")
	item.Author = strings.Join(item.Authors, ", ")
	item.ReaderAliases = map[string][]string{}
	for _, n := range append(elements(root, "td"), fields["read by"]) {
		for _, anchor := range elements(n, "a") {
			if reader := nodeText(anchor); reader != "" && readerHref.MatchString(attr(anchor, "href")) {
				item.Readers = addUnique(item.Readers, reader)
				for _, name := range requested {
					if aliasMatches(name, reader) {
						item.ReaderAliases[reader] = addUnique(item.ReaderAliases[reader], name)
					}
				}
			}
		}
	}
	for _, a := range elements(root, "a") {
		if hasClass(a, "download-cover") {
			item.CoverURL = coverURL("librivox", address, attr(a, "href"))
			break
		}
	}
	item.Duration = nodeText(fields["running time"])
	item.Size = parseSize(nodeText(fields["zip file size"]))
	item.SizeLabel = "ZIP"
	item.Direct = archiveLink(fields["whole book (zip file)"], ".zip")
	if item.Direct == "" {
		item.Direct = archiveLink(root, ".m4b")
	}
	item.Torrent = archiveLink(fields["download torrent"], ".torrent")
	return bookCard{item: item}
}

func (a *LibriVox) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var groups [][]catalogTerm
	if strings.TrimSpace(query) != "" {
		groups = [][]catalogTerm{{{"title", query}, {"author", query}}}
	} else {
		for _, reader := range readers {
			var terms []catalogTerm
			for _, term := range readerTerms(reader) {
				terms = append(terms, catalogTerm{"reader", term})
			}
			groups = append(groups, terms)
		}
	}
	var terms []catalogTerm
	for _, g := range groups {
		for _, term := range g {
			terms = addUnique(terms, term)
		}
	}
	results := fetchBatch(terms, func(t catalogTerm) catalogHits { return a.catalog(ctx, t) })
	hits := map[catalogTerm][]string{}
	var notes []string
	var incomplete error
	rejected := 0
	for i, result := range results {
		if result.err != nil {
			incomplete = publicError("Не все запросы к каталогу LibriVox выполнены. Повторите поиск.")
		}
		hits[terms[i]] = result.urls
		rejected += result.rejected
		if result.limited {
			notes = addUnique(notes, "Показана часть выдачи LibriVox. Уточните запрос.")
		}
	}
	var found [][]string
	identity := func(s string) string { return s }
	for _, group := range groups {
		var urls [][]string
		for _, term := range group {
			urls = append(urls, hits[term])
		}
		found = append(found, balanced(urls, identity))
	}
	urls := balanced(found, identity)
	if len(urls) > bookLimit {
		notes = addUnique(notes, "Показана часть выдачи LibriVox. Уточните запрос.")
		urls = urls[:bookLimit]
	}
	var books []model.Item
	for _, b := range fetchBatch(urls, func(s string) bookCard { return a.book(ctx, s, readers) }) {
		switch {
		case b.err != nil:
			incomplete = publicError("Не все карточки LibriVox доступны. Повторите поиск.")
		case b.rejected:
			rejected++
		default:
			books = append(books, b.item)
		}
	}
	if len(books) == 0 && rejected > 0 {
		notes = append(notes, fmt.Sprintf("Русский язык записи не подтверждён (%d).", rejected))
	}
	return books, notes, incomplete
}

// TopicCover recovers the cover of a saved edition from its original book page.
func (a *LibriVox) TopicCover(ctx context.Context, id string) string {
	if page := model.LibriVoxPage(id); page != "" {
		return a.book(ctx, page, nil).item.CoverURL
	}
	return ""
}

func (a *LibriVox) Download(ctx context.Context, token string) ([]byte, error) {
	if !allowedURL(token, "archive.org") {
		return nil, publicError("Недопустимая ссылка на торрент LibriVox.")
	}
	u, _ := url.Parse(token)
	if !strings.HasSuffix(strings.ToLower(u.Path), ".torrent") {
		return nil, publicError("Недопустимая ссылка на торрент LibriVox.")
	}
	b, _, e := read(ctx, a.client, token, maxTorrent)
	return b, e
}
