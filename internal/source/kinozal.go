package source

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"
)

const kinozalSite = "https://kinozal.me"

type Kinozal struct {
	bookSource
	public *http.Client // No tracker cookies or credentials on the Keepers' site.
}

func NewKinozal(c *http.Client) *Kinozal {
	return &Kinozal{bookSource{c}, newClient(6 * time.Second)}
}

var kinoUnits = strings.NewReplacer("КБ", "KB", "МБ", "MB", "ГБ", "GB", "ТБ", "TB")
var kinoCategory = regexp.MustCompile(`\b2\b`)

func kinoRows(doc *html.Node, h http.Header) ([]candidate, error) {
	var found []candidate
	for _, row := range elements(doc, "tr") {
		var cells []*html.Node
		for n := range row.ChildNodes() {
			if n.Type == html.ElementNode && n.Data == "td" {
				cells = append(cells, n)
			}
		}
		if len(cells) < 5 || !hasClass(cells[1], "nam") || !hasClass(cells[0], "bt") {
			continue
		}
		images := elements(cells[0], "img")
		if len(images) > 0 && attr(images[0], "onclick") != "" && !kinoCategory.MatchString(attr(images[0], "onclick")) {
			continue
		}
		for _, link := range elements(cells[1], "a") {
			u, err := url.Parse(attr(link, "href"))
			if err != nil || u.Host != "" || u.Scheme != "" || u.Path != "/details.php" {
				continue
			}
			id := u.Query().Get("id")
			if !topicNumber.MatchString(id) {
				continue
			}
			c := candidate{id: id, title: nodeText(link), card: kinozalSite + "/details.php?id=" + id, torrent: id, size: parseSize(kinoUnits.Replace(nodeText(cells[3])))}
			if hasClass(cells[4], "sl_s") {
				c.seeds = number(nodeText(cells[4]))
				if c.seeds != nil {
					c.observed = observedDate(h)
				}
			}
			found = append(found, c)
			break
		}
	}
	if len(found) > 0 || strings.Contains(blockText(doc), "Найдено 0 раздач") {
		return found, nil
	}
	return nil, publicError("Не удалось распознать выдачу Kinozal. Проверьте вход и доступность сайта.")
}
func (a *Kinozal) candidates(ctx context.Context, term string, byReader bool) ([]candidate, error) {
	encoded, err := charmap.Windows1251.NewEncoder().String(term)
	if err != nil {
		return nil, publicError("Форма Kinozal не поддерживает символы запроса.")
	}
	lookup := func(mode string) ([]candidate, error) {
		q := url.Values{"s": {encoded}, "c": {"2"}, "g": {mode}}
		b, h, err := read(ctx, a.client, kinozalSite+"/browse.php?"+q.Encode(), 2<<20)
		if err != nil {
			return nil, err
		}
		return kinoRows(parseHTML(decodePage(b, h)), h)
	}
	if !byReader {
		return lookup("0")
	}
	// Some releases credit the reader in the person index, others only in the title.
	people, peopleErr := lookup("1")
	titles, titleErr := lookup("0")
	if peopleErr != nil {
		return titles, peopleErr
	}
	if titleErr != nil {
		return people, titleErr
	}
	return balanced([][]candidate{people, titles}, func(c candidate) string { return c.id }), nil
}
func (a *Kinozal) Search(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	return trackerSearch(ctx, query, readers, false, a.candidates, func(c candidate) release {
		b, h, err := read(ctx, a.client, c.card, 2<<20)
		if err != nil {
			return c.unavailableCard(err)
		}
		doc := parseHTML(decodePage(b, h))
		var credits, tech string
		for n := range doc.Descendants() {
			if n.Type != html.ElementNode {
				continue
			}
			if n.Data == "img" && hasClass(n, "p200") && c.coverURL == "" {
				c.coverURL = coverURL("kinozal", c.card, attr(n, "src"))
			}
			if n.Data == "h2" && hasClass(n.Parent, "lbls") && credits == "" {
				credits = blockText(n)
			}
			if attr(n, "id") == "tabs" && tech == "" {
				tech = blockText(n)
			}
		}
		if credits == "" {
			if loginForm(doc) {
				return c.unavailableCard(LoginRequired("Для просмотра карточки требуется вход в Kinozal."))
			}
			return c.unavailableCard(publicError("Не удалось прочитать описание раздачи Kinozal."))
		}
		card := credits + "\n" + tech
		if !c.russian(card, false) {
			if c.languageUnspecified(card) {
				return release{item: c.unverifiedLanguageItem(card)}
			}
			return release{reason: "Русский язык озвучки не подтверждён"}
		}
		return release{item: c.item(card)}
	})
}
func (a *Kinozal) Download(ctx context.Context, id string) ([]byte, error) {
	if !topicNumber.MatchString(id) {
		return nil, publicError("Обновите поиск для скачивания раздачи Kinozal.")
	}
	return forumDownload(ctx, a.client, kinozalSite+"/download.php?id="+id, "Kinozal")
}
