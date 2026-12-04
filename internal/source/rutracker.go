package source

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
)

const rutrackerSearch = "https://rutracker.org/forum/tracker.php"

// Forum IDs mapped to AudioAudiobook in Jackett's RuTracker.cs.
var ruForums = strings.Fields("2413 1501 1580 525 2326 574 1036 400 2389 2388 2387 661 2348 2327 695 399 402 467 490 499 2137 2127 2324 2325 2342 530 2152 2328 1350 403 1279 716 2165 401 1909")
var ruWildcard = regexp.MustCompile(`[^a-zA-Zа-яА-ЯёЁ0-9]+`)

type RuTracker struct{ bookSource }

func NewRuTracker(client *http.Client) *RuTracker {
	return &RuTracker{bookSource{scopedClient(client)}}
}

func ruForumRow(row *html.Node, h http.Header) (candidate, bool) {
	var cells []*html.Node
	for n := range row.ChildNodes() {
		if n.Type == html.ElementNode && n.Data == "td" {
			cells = append(cells, n)
		}
	}
	var c candidate
	var forum, attachment string
	for _, cell := range cells {
		switch {
		case hasClass(cell, "f-name-col"):
			for _, a := range elements(cell, "a") {
				for _, file := range []string{"tracker.php", "viewforum.php"} {
					if u := forumURL(rutrackerSearch, attr(a, "href"), file); u != nil {
						forum = u.Query().Get("f")
						break
					}
				}
			}
		case hasClass(cell, "t-title-col"):
			for _, a := range elements(cell, "a") {
				if !hasClass(a, "tLink") {
					continue
				}
				u := forumURL(rutrackerSearch, attr(a, "href"), "viewtopic.php")
				if u != nil && topicNumber.MatchString(u.Query().Get("t")) {
					c.id = u.Query().Get("t")
					c.title = nodeText(a)
					break
				}
			}
		case hasClass(cell, "tor-size"):
			rawSize := attr(cell, "data-ts_text")
			c.size = number(rawSize)
			if c.size == nil {
				c.size = parseSize(rawSize)
			}
			for _, a := range elements(cell, "a") {
				if hasClass(a, "tr-dl") {
					if u := forumURL(rutrackerSearch, attr(a, "href"), "dl.php"); u != nil {
						attachment = u.Query().Get("t")
					}
					break
				}
			}
		}
	}
	if forum == "" || c.id == "" || c.title == "" {
		return candidate{}, false
	}
	if !slices.Contains(ruForums, forum) {
		return candidate{}, true
	}
	c.card = "https://rutracker.org/forum/viewtopic.php?t=" + c.id
	if attachment == c.id {
		c.torrent = attachment
	}
	if len(cells) >= 7 && !strings.Contains(strings.ToLower(nodeText(cells[6])), "дн") {
		if counts := elements(cells[6], "b"); len(counts) > 0 {
			c.seeds = number(nodeText(counts[0]))
			if c.seeds != nil {
				c.observed = observedDate(h)
			}
		}
	}
	return c, true
}

func (a *RuTracker) candidates(ctx context.Context, term string, _ bool) ([]candidate, error) {
	params := url.Values{"nm": {ruWildcard.ReplaceAllString(term, "%")}, "f": {strings.Join(ruForums, ",")}}
	b, h, e := read(ctx, a.client, rutrackerSearch+"?"+params.Encode(), 2<<20)
	if e != nil {
		return nil, e
	}
	doc := parseHTML(decodePage(b, h))
	var table *html.Node
	for _, n := range elements(doc, "table") {
		if attr(n, "id") == "tor-tbl" {
			table = n
			break
		}
	}
	if table == nil {
		if loginForm(doc) {
			return nil, LoginRequired("Для поиска требуется вход в RuTracker.")
		}
		if strings.Contains(strings.ToLower(blockText(doc)), "ничего не найдено") {
			return nil, nil
		}
		return nil, publicError("Не удалось распознать выдачу RuTracker.")
	}
	var rows []candidate
	recognized := false
	for _, row := range elements(table, "tr") {
		if c, ok := ruForumRow(row, h); ok {
			recognized = true
			if c.id != "" {
				rows = append(rows, c)
			}
		}
	}
	if !recognized && !strings.Contains(strings.ToLower(blockText(table)), "ничего не найдено") {
		return nil, publicError("Не удалось распознать строки выдачи RuTracker.")
	}
	return rows, nil
}
func (a *RuTracker) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return trackerSearch(ctx, query, readers, true, a.candidates, func(c candidate) release {
		return forumRelease(ctx, a.client, c, "rutracker", "RuTracker", "post_body")
	})
}

// TopicCover reads only the first post of this edition. Catalog rows do not
// contain artwork and do not need a tracker search or a download session.
func (a *RuTracker) TopicCover(ctx context.Context, id string) string {
	if !topicNumber.MatchString(id) {
		return ""
	}
	page := "https://rutracker.org/forum/viewtopic.php?t=" + id
	data, headers, err := read(ctx, a.client, page, 1<<20)
	if err != nil {
		return ""
	}
	for node := range parseHTML(decodePage(data, headers)).Descendants() {
		if node.Type == html.ElementNode && hasClass(node, "post_body") {
			return leadCover("rutracker", page, node)
		}
	}
	return ""
}

func (a *RuTracker) Download(ctx context.Context, topic string) ([]byte, error) {
	if !topicNumber.MatchString(topic) {
		return nil, publicError("Ссылка на раздачу RuTracker устарела. Повторите поиск.")
	}
	return forumDownload(ctx, a.client, "https://rutracker.org/forum/dl.php?t="+topic, "RuTracker")
}
