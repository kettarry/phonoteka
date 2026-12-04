package source

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/text/encoding/charmap"
)

// NNMClub uses the public search form and keeps its guest cookies in memory.
type NNMClub struct {
	bookSource
	bulk *http.Client
}

const nnmOrigin = "https://nnmclub.to"
const nnmSearch = nnmOrigin + "/forum/tracker.php"

var nnmForums = []string{"735", "438", "485", "473", "472", "471", "895", "470", "896", "480"}
var nnmCount = regexp.MustCompile(`(?i)Результатов поиска:\s*([0-9]+)`)

func NewNNMClub() *NNMClub {
	client := newClient(8 * time.Second)
	client.Jar, _ = cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	return NewNNMClubWithClient(client)
}

// NewNNMClubWithClient binds one application session to this adapter.
func NewNNMClubWithClient(client *http.Client) *NNMClub {
	return &NNMClub{bookSource: bookSource{scopedClient(client)}, bulk: newClient(15 * time.Second)}
}
func nnmURL(raw, path string) *url.URL { return forumURL(nnmSearch, raw, path) }
func nnmID(n *html.Node, path, key string) (string, string) {
	for _, anchor := range elements(n, "a") {
		if u := nnmURL(attr(anchor, "href"), path); u != nil {
			ids := u.Query()[key]
			if len(ids) == 1 && topicNumber.MatchString(ids[0]) {
				return ids[0], nodeText(anchor)
			}
		}
	}
	return "", ""
}
func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// Read the defaults from the site's form so its current sort and filter
// values travel with the query. Only verified audiobook forums are selected.
func nnmFormValues(doc *html.Node) (url.Values, error) {
	for _, form := range elements(doc, "form") {
		if !strings.EqualFold(attr(form, "method"), "post") || nnmURL(attr(form, "action"), "tracker.php") == nil {
			continue
		}
		values := url.Values{}
		hasSearch := false
		for _, input := range elements(form, "input") {
			key := attr(input, "name")
			if key == "" || hasAttr(input, "disabled") {
				continue
			}
			if key == "nm" {
				hasSearch = true
				continue
			}
			value := attr(input, "value")
			switch strings.ToLower(attr(input, "type")) {
			case "hidden", "text":
				values.Add(key, value)
			case "checkbox", "radio":
				if hasAttr(input, "checked") {
					if !hasAttr(input, "value") {
						value = "on"
					}
					values.Add(key, value)
				}
			case "submit":
				if key == "submit" {
					values.Set(key, value)
				}
			}
		}
		for _, sel := range elements(form, "select") {
			key := attr(sel, "name")
			if key == "" {
				continue
			}
			var selected []string
			options := elements(sel, "option")
			for _, option := range options {
				value := attr(option, "value")
				if key == "f[]" {
					if slices.Contains(nnmForums, value) {
						selected = append(selected, value)
					}
				} else if hasAttr(option, "selected") {
					selected = append(selected, value)
				}
			}
			if key != "f[]" && len(selected) == 0 && !hasAttr(sel, "multiple") && len(options) > 0 {
				selected = []string{attr(options[0], "value")}
			}
			values[key] = selected
		}
		if hasSearch && len(values["f[]"]) > 0 {
			// The result parser uses the forum and uploader columns even when
			// the account's default view hides them.
			values.Set("shf", "1")
			values.Set("sha", "1")
			return values, nil
		}
	}
	if loginForm(doc) {
		return nil, LoginRequired("Для поиска требуется вход в NNM-Club.")
	}
	return nil, publicError("Форма поиска NNM-Club изменилась.")
}
func nnmBookForum(cell *html.Node) bool {
	for _, a := range elements(cell, "a") {
		u := nnmURL(attr(a, "href"), "tracker.php")
		if u == nil {
			continue
		}
		if id := u.Query().Get("f"); slices.Contains(nnmForums, id) {
			return true
		}
		if strings.Contains(strings.ToLower(nodeText(a)), "аудиокниг") {
			return true
		}
	}
	return false
}
func nnmResults(doc *html.Node, h http.Header) ([]candidate, error) {
	var rows []candidate
	for _, row := range elements(doc, "tr") {
		var cells []*html.Node
		for child := range row.ChildNodes() {
			if child.Type == html.ElementNode && child.Data == "td" {
				cells = append(cells, child)
			}
		}
		if len(cells) < 7 || !nnmBookForum(cells[1]) {
			continue
		}
		topic, title := nnmID(cells[2], "viewtopic.php", "t")
		if topic == "" || title == "" {
			continue
		}
		attachment, _ := nnmID(cells[4], "download.php", "id")
		c := candidate{id: topic, title: title, size: parseSize(nodeText(cells[5])), torrent: attachment, card: nnmOrigin + "/forum/viewtopic.php?t=" + topic}
		if hasClass(cells[6], "seedmed") && strings.EqualFold(attr(cells[6], "title"), "Seeders") {
			c.seeds = number(nodeText(cells[6]))
			if c.seeds != nil {
				c.observed = observedDate(h)
			}
		}
		rows = append(rows, c)
	}
	if len(rows) > 0 {
		return rows, nil
	}
	if count := nnmCount.FindStringSubmatch(blockText(doc)); len(count) > 0 && count[1] == "0" {
		return nil, nil
	}
	for _, cell := range elements(doc, "td") {
		if hasClass(cell, "row1") && attr(cell, "colspan") != "" && strings.EqualFold(nodeText(cell), "Не найдено") {
			return nil, nil
		}
	}
	if loginForm(doc) {
		return nil, LoginRequired("NNM-Club запросил вход.")
	}
	return nil, publicError("Не удалось распознать выдачу NNM-Club.")
}
func (a *NNMClub) candidates(ctx context.Context, term string, _ bool) ([]candidate, error) {
	b, h, e := read(ctx, a.client, nnmSearch, 2<<20)
	if e != nil {
		return nil, e
	}
	values, e := nnmFormValues(parseHTML(decodePage(b, h)))
	if e != nil {
		return nil, e
	}
	values.Set("nm", term)
	for key, vals := range values {
		for i, v := range vals {
			encoded, e := charmap.Windows1251.NewEncoder().String(v)
			if e != nil {
				return nil, publicError("Форма NNM-Club не поддерживает символы запроса.")
			}
			values[key][i] = encoded
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, nnmSearch, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, publicError("Не удалось подготовить поиск NNM-Club.")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var rows []candidate
	// A listing normally has 50 rows, while the shared card budget is 16.
	// Continue only when the first window did not fill it and the site offers another.
	const pageLimit = 2
	for page := 1; page <= pageLimit; page++ {
		data, headers, err := readRequest(a.client, request, 2<<20)
		if err != nil {
			return rows, err
		}
		doc := parseHTML(decodePage(data, headers))
		batch, err := nnmResults(doc, headers)
		if err != nil {
			return rows, err
		}
		rows = append(rows, batch...)
		if len(rows) >= 16 || len(batch) == 0 || page == pageLimit {
			break
		}
		var next *url.URL
		for _, anchor := range elements(doc, "a") {
			u := nnmURL(attr(anchor, "href"), "tracker.php")
			if u != nil && u.Query().Get("start") == strconv.Itoa(page*50) {
				u.Fragment = ""
				next = u
				break
			}
		}
		if next == nil {
			break
		}
		request, err = http.NewRequestWithContext(ctx, http.MethodGet, next.String(), nil)
		if err != nil {
			return rows, publicError("Не удалось открыть следующую страницу NNM-Club.")
		}
	}
	return rows, nil
}
func (a *NNMClub) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return trackerSearch(ctx, query, readers, true, a.candidates, func(c candidate) release {
		return forumRelease(ctx, a.client, c, "nnmclub", "NNM-Club", "postbody")
	})
}

// TopicCover recovers the first-post illustration for a favourite saved without artwork.
func (a *NNMClub) TopicCover(ctx context.Context, id string) string {
	return forumTopicCover(ctx, a.client, nnmOrigin, "nnmclub", "postbody", id)
}

// readNNMFile reports the first redirect without following it. The caller
// decides whether a fresh request may be made with the separate public client.
func readNNMFile(ctx context.Context, client *http.Client, address string) ([]byte, *url.URL, error) {
	var redirect *url.URL
	c := *client
	c.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if r.Response != nil && r.Response.StatusCode == http.StatusFound {
			redirect = r.URL
		}
		return http.ErrUseLastResponse
	}
	data, err := forumDownload(ctx, &c, address, "NNM-Club")
	return data, redirect, err
}

func nnmTicket(u *url.URL, id string) bool {
	if u == nil || u.Scheme != "https" || u.Host != "bulk.nnmclub.to" || u.User != nil || u.Fragment != "" || u.EscapedPath() != "/download.php" || len(u.RawQuery) > 16384 {
		return false
	}
	fields, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(fields) == 3 && slices.Equal(fields["id"], []string{id}) && len(fields["csid"]) == 1 && len(fields["uid"]) == 1
}
func (a *NNMClub) Download(ctx context.Context, attachment string) ([]byte, error) {
	if !topicNumber.MatchString(attachment) {
		return nil, publicError("Ссылка на вложение NNM-Club устарела. Повторите поиск.")
	}
	data, location, err := readNNMFile(ctx, a.client, nnmOrigin+"/forum/download.php?id="+attachment)
	if !nnmTicket(location, attachment) {
		return data, err
	}
	// The forum issued this short-lived ticket for the selected attachment.
	// Start a new request without the forum's transport, cookies, or Referer.
	data, location, err = readNNMFile(ctx, a.bulk, location.String())
	if location != nil && location.Scheme == "https" && location.User == nil && (location.Host == "nnmclub.to" || location.Host == "bulk.nnmclub.to") && (location.EscapedPath() == "/forum/login.php" || location.EscapedPath() == "/login.php") {
		return nil, LoginRequired("Для получения файла требуется вход в NNM-Club.")
	}
	return data, err
}
