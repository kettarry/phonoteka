package source

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
)

type RuTor struct{ bookSource }

func NewRuTor() *RuTor { return &RuTor{bookSource{newClient(4 * time.Second)}} }

var (
	rutorOrigins  = []string{"https://rutor.is", "https://rutor.info"}
	topicPath     = regexp.MustCompile(`^/torrent/([0-9]{1,16})(?:/[a-zA-Z0-9_%+.~=-]*)?/?$`)
	topicNumber   = regexp.MustCompile(`^[0-9]{1,16}$`)
	bookKind      = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_])(?:аудиокниг[аи]|аудиоспектакль|радиоспектакль|audiobook)(?:$|[^\pL\pN_])`)
	audioYear     = regexp.MustCompile(`(?im)^\s*Год издания аудио\s*книги\s*:\s*[12][0-9]{3}\b`)
	seedRow       = regexp.MustCompile(`(?im)^\s*Раздают[ \t]+([0-9]+)\s*$`)
	seenRow       = regexp.MustCompile(`(?im)^\s*Сидер замечен\s+(\d{2}-\d{2}-\d{4} \d{2}:\d{2}:\d{2})`)
	totalDuration = regexp.MustCompile(`(?im)^[ \t]*(?:общее время звучания|общая (?:длительность|продолжительность))[ \t]*:[ \t]*([^\r\n<]+)`)
	trackList     = regexp.MustCompile(`(?im)^[ \t]*(?:трек[ -]?лист|список треков|(?:диск|cd)[ \t]*[№#]?[ \t]*[0-9]+)(?:$|[^\pL\pN])`)
)

func observedDate(h http.Header) *float64 {
	d, e := http.ParseTime(h.Get("Date"))
	if e != nil {
		return nil
	}
	age := int64(0)
	if s := h.Get("Age"); s != "" {
		age, e = strconv.ParseInt(s, 10, 64)
		if e != nil || age < 0 {
			return nil
		}
	}
	now := time.Now().Unix()
	obs := float64(min(now-age, d.Unix()))
	return &obs
}

func rutorRows(site, markup string, observed *float64) ([]candidate, bool) {
	doc := parseHTML(markup)
	var index *html.Node
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && attr(n, "id") == "index" {
			index = n
			break
		}
	}
	if index == nil {
		lower := strings.ToLower(markup)
		return nil, strings.Contains(lower, "ничего не найдено") || strings.Contains(lower, "раздач не найдено")
	}
	var rows []candidate
	for _, row := range elements(index, "tr") {
		c := candidate{size: parseSize(blockText(row)), observed: observed}
		var dl string
		for _, a := range elements(row, "a") {
			href := attr(a, "href")
			if hasClass(a, "downgif") {
				dl = href
			}
			u, e := url.Parse(href)
			if e != nil || u.Host != "" || u.Scheme != "" || u.User != nil {
				continue
			}
			if m := topicPath.FindStringSubmatch(u.EscapedPath()); m != nil {
				c.id = m[1]
				c.card = site + u.EscapedPath()
				c.title = nodeText(a)
			}
		}
		if c.id == "" || c.title == "" {
			continue
		}
		for _, span := range elements(row, "span") {
			if hasClass(span, "green") {
				c.seeds = number(nodeText(span))
				break
			}
		}
		if c.seeds == nil {
			c.observed = nil
		}
		base, _ := url.Parse(site)
		if target, e := base.Parse(dl); e == nil && (target.Scheme == "http" || target.Scheme == "https") && target.User == nil && strings.TrimSuffix(target.Path, "/") == "/download/"+c.id {
			switch target.Host {
			case "rutor.is", "rutor.info", "d.rutor.is", "d.rutor.info":
				c.torrent = c.id
			}
		}
		rows = append(rows, c)
	}
	return rows, true
}
func (a *RuTor) page(ctx context.Context, path string) ([]candidate, error) {
	for _, site := range rutorOrigins {
		if ctx.Err() != nil {
			break
		}
		b, h, e := read(ctx, a.client, site+path, 2<<20)
		if e != nil {
			continue
		}
		if rows, ok := rutorRows(site, decodePage(b, h), observedDate(h)); ok {
			return rows, nil
		}
	}
	return nil, publicError("Поиск RuTor недоступен. Повторите запрос позже.")
}

func (a *RuTor) candidates(ctx context.Context, term string, byReader bool) ([]candidate, error) {
	mode := "100"
	if byReader {
		mode = "010"
	}
	path := "/search/0/11/" + mode + "/"
	recent, e := a.page(ctx, path+"2/"+url.PathEscape(term))
	if e != nil || !byReader || len(recent) == 0 {
		return recent, e
	}
	older, err := a.page(ctx, path+"1/"+url.PathEscape(term))
	return balanced([][]candidate{recent, older}, func(c candidate) string { return c.id }), err
}

func rutorCard(markup, address string) (string, string) {
	doc := parseHTML(markup)
	root := doc
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && attr(n, "id") == "details" {
			root = n
			break
		}
	}
	// If no details table exists, stop before related editions and visitor comments.
	var cutoff *html.Node
	for n := range root.Descendants() {
		id := attr(n, "id")
		if id == "comments" || id == "commentlist" || id == "cem" || n.Type == html.CommentNode && strings.HasPrefix(strings.ToLower(strings.TrimSpace(n.Data)), "comments") || n.Data == "legend" && strings.HasPrefix(strings.ToLower(nodeText(n)), "связанные раздачи") {
			cutoff = n
			break
		}
	}
	if cutoff != nil {
		for n := cutoff; n != root; n = n.Parent {
			for sibling := n.NextSibling; sibling != nil; {
				next := sibling.NextSibling
				n.Parent.RemoveChild(sibling)
				sibling = next
			}
		}
		cutoff.Parent.RemoveChild(cutoff)
	}
	var cover string
	if root != doc {
		cover = leadCover("rutor", address, root)
	}
	return blockText(root), cover
}

// TopicCover recovers the first illustration from an older favourite's public release page.
func (a *RuTor) TopicCover(ctx context.Context, id string) string {
	if !topicNumber.MatchString(id) {
		return ""
	}
	for _, origin := range rutorOrigins {
		if ctx.Err() != nil {
			break
		}
		page := origin + "/torrent/" + id
		b, headers, err := read(ctx, a.client, page, 1<<20)
		if err != nil {
			continue
		}
		_, cover := rutorCard(decodePage(b, headers), page)
		if cover != "" {
			return cover
		}
	}
	return ""
}

func rutorDuration(card string) string {
	// Disc and track times below the track list describe parts of the recording.
	if heading := trackList.FindStringIndex(card); heading != nil {
		card = card[:heading[0]]
	}
	if total := totalDuration.FindStringSubmatch(card); total != nil {
		return strings.TrimSpace(trimNextLabel(total[1]))
	}
	fields := fieldStart["duration"].FindAllStringSubmatch(card, 2)
	if len(fields) != 1 || strings.Contains(fields[0][1], "<") {
		return ""
	}
	return strings.TrimSpace(trimNextLabel(fields[0][1]))
}

func rutorBook(title, card string) bool {
	if bookKind.MatchString(title) || audioYear.MatchString(card) {
		return true
	}
	for _, field := range fieldStart["genre"].FindAllStringSubmatch(card, -1) {
		if bookKind.MatchString(trimNextLabel(field[1])) {
			return true
		}
	}
	return false
}

func (a *RuTor) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return trackerSearch(ctx, query, readers, false, a.candidates, func(c candidate) release {
		if err := ctx.Err(); err != nil {
			return release{err: err}
		}
		b, h, e := read(ctx, a.client, c.card, 1<<20)
		card := ""
		if e == nil {
			card, c.coverURL = rutorCard(decodePage(b, h), c.card)
		}
		r := release{cardFailed: strings.TrimSpace(card) == ""}
		if !rutorBook(c.title, card) {
			r.reason = "Тип «аудиокнига» не подтверждён"
			return r
		}
		if !c.russian(card, true) {
			if !r.cardFailed && c.languageUnspecified(card) {
				r.item = c.unverifiedLanguageItem(card)
				r.item.Duration = rutorDuration(card)
				return r
			}
			r.reason = "Русский язык озвучки не подтверждён"
			return r
		}
		seeds := number(field(card, "seeds"))
		if seeds == nil {
			if m := seedRow.FindStringSubmatch(card); len(m) > 0 {
				seeds = number(m[1])
			}
		}
		if seeds != nil {
			c.seeds = seeds
			c.observed = observedDate(h)
			if m := seenRow.FindStringSubmatch(card); *seeds > 0 && len(m) > 0 {
				c.observed = nil
				loc, err := time.LoadLocation("Europe/Moscow")
				if err == nil {
					if d, err := time.ParseInLocation("02-01-2006 15:04:05", m[1], loc); err == nil {
						timestamp := float64(d.Unix())
						c.observed = &timestamp
					}
				}
			}
		}
		r.item = c.item(card)
		r.item.Duration = rutorDuration(card)
		if r.item.Duration == "" {
			r.item.Duration = rutorDuration(c.title)
		}
		r.item.PageURL = c.card
		return r
	})
}
func (a *RuTor) Download(ctx context.Context, token string) ([]byte, error) {
	if !topicNumber.MatchString(token) {
		return nil, publicError("У этой раздачи нет ссылки на .torrent.")
	}
	b, _, e := read(ctx, a.client, "https://d.rutor.info/download/"+token, maxTorrent)
	return b, e
}
