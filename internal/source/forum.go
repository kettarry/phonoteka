package source

import (
	"bytes"
	"context"
	"golang.org/x/net/html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func scopedClient(client *http.Client) *http.Client {
	scoped := *client
	scoped.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if scoped.Timeout <= 0 || scoped.Timeout > 20*time.Second {
		scoped.Timeout = 20 * time.Second
	}
	return &scoped
}
func forumURL(base, raw, file string) *url.URL {
	origin, err := url.Parse(base)
	if err != nil {
		return nil
	}
	u, err := origin.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, origin.Host) || u.EscapedPath() != "/forum/"+file {
		return nil
	}
	return u
}
func loginForm(doc *html.Node) bool {
	for _, input := range elements(doc, "input") {
		if strings.EqualFold(attr(input, "type"), "password") {
			return true
		}
	}
	return false
}

// Only artwork in the release post belongs to the saved recording.
func forumTopicCover(ctx context.Context, client *http.Client, origin, sourceID, postClass, id string) string {
	if !topicNumber.MatchString(id) {
		return ""
	}
	page := origin + "/forum/viewtopic.php?t=" + id
	data, headers, err := read(ctx, client, page, 1<<20)
	if err != nil {
		return ""
	}
	for node := range parseHTML(decodePage(data, headers)).Descendants() {
		if node.Type == html.ElementNode && hasClass(node, postClass) {
			return leadCover(sourceID, page, node)
		}
	}
	return ""
}

func forumRelease(ctx context.Context, client *http.Client, c candidate, sourceID, source, postClass string) release {
	data, headers, err := read(ctx, client, c.card, 1<<20)
	if err != nil {
		return c.unavailableCard(err)
	}
	doc := parseHTML(decodePage(data, headers))
	// Only the release post can attest to the language and performers.
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || !hasClass(n, postClass) {
			continue
		}
		c.coverURL = leadCover(sourceID, c.card, n)
		card := blockText(n)
		if !c.russian(card, false) {
			if strings.TrimSpace(card) != "" && c.languageUnspecified(card) {
				return release{item: c.unverifiedLanguageItem(card)}
			}
			return release{reason: "Русский язык озвучки не подтверждён"}
		}
		return release{item: c.item(card)}
	}
	if loginForm(doc) {
		return c.unavailableCard(LoginRequired("Для просмотра карточки требуется вход в " + source + "."))
	}
	return c.unavailableCard(publicError("Не удалось распознать карточку " + source + "."))
}
func forumDownload(ctx context.Context, client *http.Client, address, source string) ([]byte, error) {
	b, h, e := read(ctx, client, address, maxTorrent)
	if e != nil {
		return nil, e
	}
	if strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "text/html") || bytes.HasPrefix(bytes.TrimSpace(b), []byte("<")) {
		if loginForm(parseHTML(decodePage(b, h))) {
			return nil, LoginRequired("Для получения файла требуется вход в " + source + ".")
		}
		return nil, publicError(source + " вернул страницу вместо .torrent. Проверьте вход в настройках источника.")
	}
	return b, nil
}
