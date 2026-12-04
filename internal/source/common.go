// Package source searches public catalogs and configured local indexers.
package source

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"
)

const maxTorrent = 16 << 20

type publicError string

func (e publicError) Error() string         { return string(e) }
func (e publicError) PublicMessage() string { return string(e) }

// LoginRequired reports an explicit authentication response from the tracker.
type LoginRequired string

func (e LoginRequired) Error() string         { return string(e) }
func (e LoginRequired) PublicMessage() string { return string(e) }

func accountTracker(host string) bool {
	return host == "rutracker.org" || host == "kinozal.me" || host == "nnmclub.to"
}

type bookSource struct{ client *http.Client }

func (bookSource) Supports(kind string) bool { return kind == "audiobook" }

func newClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func read(ctx context.Context, c *http.Client, address string, limit int64) ([]byte, http.Header, error) {
	r, e := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if e != nil {
		return nil, nil, publicError("Недопустимый адрес источника.")
	}
	return readRequest(c, r, limit)
}

func readRequest(c *http.Client, r *http.Request, limit int64) ([]byte, http.Header, error) {
	r.Header.Set("User-Agent", "MediaSearch/1.0")
	if r.URL.Host == "librivox.org" && r.URL.Path == "/advanced_search" {
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	resp, e := c.Do(r)
	if e != nil {
		return nil, nil, publicError("Источник недоступен. Проверьте подключение и повторите запрос.")
	}
	defer resp.Body.Close()
	switch {
	case strings.EqualFold(resp.Header.Get("cf-mitigated"), "challenge"):
		return nil, nil, publicError("Сайт запросил проверку браузера. Откройте раздачу или поиск в обычном браузере.")
	case strings.HasPrefix(strings.ToLower(resp.Header.Get("Location")), "magnet:"):
		return nil, nil, publicError("Источник предлагает только magnet-ссылку.")
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		if target, err := r.URL.Parse(resp.Header.Get("Location")); err == nil && target.Scheme == r.URL.Scheme && target.Host == r.URL.Host && strings.HasSuffix(target.Path, "/login.php") {
			if accountTracker(r.URL.Hostname()) {
				return nil, nil, LoginRequired("Источник запросил вход. Подключите аккаунт и повторите попытку.")
			}
			return nil, nil, publicError("Источник запросил вход. Откройте настройки аккаунта.")
		}
		return nil, nil, publicError("Источник перенаправил запрос на другую страницу.")
	case resp.StatusCode == http.StatusUnauthorized && accountTracker(r.URL.Hostname()):
		return nil, nil, LoginRequired("Источник запросил вход. Подключите аккаунт и повторите попытку.")
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, nil, publicError("Источник отклонил запрос. Проверьте настройки доступа.")
	case resp.StatusCode == 429:
		return nil, nil, publicError("Источник ограничил частоту запросов. Повторите поиск позже.")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, nil, publicError("Источник ответил ошибкой HTTP " + strconv.Itoa(resp.StatusCode) + ".")
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil {
		return nil, nil, publicError("Не удалось прочитать ответ источника.")
	}
	if int64(len(data)) > limit {
		return nil, nil, publicError("Ответ источника превышает допустимый размер.")
	}
	return data, resp.Header, nil
}

func allowedURL(s, domain string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == domain || strings.HasSuffix(host, "."+domain)
}

var charsetRE = regexp.MustCompile(`(?i)charset\s*=\s*["']?([a-z0-9_-]+)`)

func decodePage(b []byte, h http.Header) string {
	_, parameters, _ := mime.ParseMediaType(h.Get("Content-Type"))
	enc := strings.ToLower(parameters["charset"])
	if enc == "" {
		if m := charsetRE.FindSubmatch(b[:min(4096, len(b))]); len(m) > 0 {
			enc = strings.ToLower(string(m[1]))
		}
	}
	if enc == "windows-1251" || enc == "cp1251" || !utf8.Valid(b) {
		decoded, _ := charmap.Windows1251.NewDecoder().Bytes(b)
		return string(decoded)
	}
	return string(b)
}

func parseHTML(s string) *html.Node {
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return &html.Node{Type: html.DocumentNode}
	}
	return doc
}
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func hasClass(n *html.Node, cls string) bool {
	return slices.Contains(strings.Fields(attr(n, "class")), cls)
}
func elements(n *html.Node, tag string) []*html.Node {
	var result []*html.Node
	if n != nil {
		for child := range n.Descendants() {
			if child.Type == html.ElementNode && child.Data == tag {
				result = append(result, child)
			}
		}
	}
	return result
}
func nodeText(n *html.Node) string {
	var text strings.Builder
	if n != nil {
		for child := range n.Descendants() {
			if child.Type == html.TextNode {
				text.WriteString(child.Data)
			}
		}
	}
	return strings.TrimSpace(text.String())
}

func blockText(n *html.Node) string {
	var buf strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			buf.WriteString(n.Data)
			return
		}
		switch n.Data {
		case "script", "style":
			return
		}
		block := false
		switch n.Data {
		case "br", "p", "div", "tr", "li", "h1", "h2", "hr":
			block = true
			buf.WriteByte('\n')
		case "td":
			buf.WriteByte(' ')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if block {
			buf.WriteByte('\n')
		}
	}
	walk(n)
	return strings.ReplaceAll(buf.String(), "\u00a0", " ")
}

func number(s string) *int64 {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 18 {
		return nil
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return nil
		}
	}
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil {
		return nil
	}
	return &n
}

var sizeRE = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?)\s*(kb|mb|gb|tb)\b`)

func parseSize(s string) *int64 {
	m := sizeRE.FindStringSubmatch(strings.ReplaceAll(s, "\u00a0", " "))
	if len(m) == 0 {
		return nil
	}
	v, _ := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
	for _, unit := range []string{"kb", "mb", "gb", "tb"} {
		v *= 1024
		if strings.EqualFold(unit, m[2]) {
			break
		}
	}
	if v >= 1<<63 {
		return nil
	}
	n := int64(v)
	return &n
}

func addUnique[T comparable](list []T, value T) []T {
	if !slices.Contains(list, value) {
		return append(list, value)
	}
	return list
}

// Share a fixed card budget among readers and put jointly found editions first.
func balanced[T any](groups [][]T, key func(T) string) []T {
	freq := map[string]int{}
	unique := make([][]T, len(groups))
	longest := 0
	for i, group := range groups {
		seen := map[string]bool{}
		for _, v := range group {
			k := key(v)
			if !seen[k] {
				seen[k] = true
				freq[k]++
				unique[i] = append(unique[i], v)
			}
		}
		longest = max(longest, len(unique[i]))
	}
	seen := map[string]bool{}
	var out []T
	for pos := 0; pos < longest; pos++ {
		for _, group := range unique {
			if pos < len(group) {
				v := group[pos]
				k := key(v)
				if !seen[k] {
					seen[k] = true
					out = append(out, v)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b T) int { return freq[key(b)] - freq[key(a)] })
	return out
}

// Fetch at most three pages at once and preserve the catalog's result order.
func fetchBatch[T, R any](items []T, fetch func(T) R) []R {
	results := make([]R, len(items))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(len(items), 3) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				results[index] = fetch(items[index])
			}
		}()
	}
	for i := range items {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	return results
}
