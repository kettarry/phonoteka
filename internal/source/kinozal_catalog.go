package source

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
)

// The Keepers' site publishes these two collections under Аудиокниги.
// Its public search form filters the displayed release titles by substring.
const keepersOrigin = "https://save.kinozal.me"

var keeperYear = regexp.MustCompile(`^[12][0-9]{3}(?:\s*[-–]\s*[12][0-9]{3})?$`)
var keeperSeeds = regexp.MustCompile(`(?i)^\s*([0-9]+)\s*сид(?:а|ов)?\s*$`)
var keeperCodec = regexp.MustCompile(`(?i)^(?:mp3|m4[ab]|flac|aac|ogg|opus|wav|ape|wma)\b`)

// SearchCatalog searches the public audiobook collections maintained by Kinozal Keepers.
func (a *Kinozal) SearchCatalog(ctx context.Context, kind, query string, readers []string) ([]model.Item, []string, error) {
	if !a.Supports(kind) {
		return nil, nil, nil
	}
	// The catalog is public. Do not send the tracker's session or its cookie jar.
	return searchKeepers(ctx, a.public, query, readers)
}

// TopicCover resolves the poster on the public Keepers' release page. Old
// recordings store the release ID but not which audiobook collection listed it.
func (a *Kinozal) TopicCover(ctx context.Context, id string) string {
	if !topicNumber.MatchString(id) {
		return ""
	}
	release := kinozalSite + "/details.php?id=" + id
	for _, group := range []string{"3866", "3806"} {
		if ctx.Err() != nil {
			break
		}
		address := keepersOrigin + "/group/" + group + "/torrent/" + id
		b, h, err := read(ctx, a.public, address, 1<<20)
		if err != nil {
			continue
		}
		for _, link := range elements(parseHTML(decodePage(b, h)), "a") {
			if attr(link, "href") != release || !hasClass(link.Parent, "torrent-poster") {
				continue
			}
			for _, img := range elements(link, "img") {
				if poster := coverURL("kinozal", address, attr(img, "src")); poster != "" {
					return poster
				}
			}
		}
	}
	return ""
}

func containsCatalogWords(text string, words []string) bool {
	text = normalized(text)
	for _, word := range words {
		if !strings.Contains(text, " "+word+" ") {
			return false
		}
	}
	return len(words) > 0
}

func searchKeepers(ctx context.Context, client *http.Client, query string, readers []string) ([]model.Item, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	terms := []string{query}
	if query == "" {
		terms = readers
	}
	titleWords := strings.Fields(normalized(query))
	var keywords []string
	for _, term := range terms {
		words := strings.Fields(normalized(term))
		if len(words) == 0 {
			continue
		}
		word := words[len(words)-1]
		if query != "" {
			for _, other := range words {
				if utf8.RuneCountInString(other) > utf8.RuneCountInString(word) {
					word = other
				}
			}
		}
		keywords = addUnique(keywords, word)
		if query == "" && len(words) > 1 {
			keywords = addUnique(keywords, words[0])
		}
	}
	var items []model.Item
	var notes []string
	var incomplete error
	seen := map[string]bool{}
	const maxPages = 2
	for _, keyword := range keywords {
		for _, group := range []string{"3806", "3866"} {
			path := "/group/" + group + "/torrents"
			for page := 0; page < maxPages; page++ {
				q := url.Values{"s": {keyword}}
				if page > 0 {
					q.Set("page", strconv.Itoa(page))
				}
				data, headers, err := read(ctx, client, keepersOrigin+path+"?"+q.Encode(), 1<<20)
				if err != nil {
					return items, notes, err
				}
				rows, more, err := keeperPage(parseHTML(decodePage(data, headers)), path, keyword, page)
				for _, item := range rows {
					titleMatches := query == "" || containsCatalogWords(item.Author+" "+item.Title, titleWords)
					if titleMatches && catalogReaderMatches(item.Readers, readers) && !seen[item.ID] {
						seen[item.ID] = true
						items = append(items, item)
					}
				}
				if err != nil {
					incomplete = err
					break
				}
				if !more {
					break
				}
				if page+1 == maxPages {
					notes = addUnique(notes, "В каталоге Хранителей проверены первые две страницы для каждого поискового слова. Уточните запрос для других записей.")
				}
			}
		}
	}
	return items, notes, incomplete
}

func keeperPage(doc *html.Node, path, keyword string, page int) ([]model.Item, bool, error) {
	const changed = publicError("Не удалось распознать выдачу каталога Хранителей Kinozal.")
	matchedForm := false
	for _, f := range elements(doc, "form") {
		if method := attr(f, "method"); method != "" && !strings.EqualFold(method, "get") {
			continue
		}
		if action := attr(f, "action"); action != "" && action != path {
			continue
		}
		for _, input := range elements(f, "input") {
			if attr(input, "name") == "s" && attr(input, "value") == keyword {
				matchedForm = true
			}
		}
	}
	if !matchedForm {
		return nil, false, changed
	}
	var table *html.Node
	for _, n := range elements(doc, "table") {
		if hasClass(n, "torrent-list") {
			table = n
			break
		}
	}
	if table == nil {
		return nil, false, changed
	}
	rows := elements(table, "tr")
	if len(rows) == 0 && !strings.Contains(blockText(table.Parent), "Ничего не найдено") {
		return nil, false, changed
	}
	var items []model.Item
	var partial error
	for _, row := range rows {
		item, err := keeperRow(row, strings.TrimSuffix(path, "/torrents"))
		if err != nil {
			partial = changed
		} else if item.ID != "" {
			items = append(items, item)
		}
	}
	for _, link := range elements(doc, "a") {
		if !hasClass(link, "fa-chevron-right") {
			continue
		}
		u, err := url.Parse(attr(link, "href"))
		if err != nil || u.Host != "" || u.Scheme != "" || u.Path != path ||
			u.Query().Get("page") != strconv.Itoa(page+1) || u.Query().Get("s") != keyword {
			return items, false, changed
		}
		return items, true, partial
	}
	return items, false, partial
}

func keeperRow(row *html.Node, group string) (model.Item, error) {
	cells := elements(row, "td")
	for _, cell := range cells {
		if hasClass(cell, "del") {
			return model.Item{}, nil
		}
	}
	if len(cells) < 6 {
		return model.Item{}, errors.New("unrecognized keepers row")
	}
	images := elements(cells[0], "img")
	if len(images) != 1 {
		return model.Item{}, errors.New("missing category")
	}
	if attr(images[0], "src") != "/pic/cat/2.gif" {
		return model.Item{}, nil
	}
	var title, id, ext string
	for _, link := range elements(cells[1], "a") {
		href := attr(link, "href")
		if hasClass(link, "ext") {
			ext = href
		}
		if rest, ok := strings.CutPrefix(href, group+"/torrent/"); ok && topicNumber.MatchString(rest) {
			id, title = rest, nodeText(link)
		}
	}
	if id == "" || title == "" || ext != kinozalSite+"/details.php?id="+id {
		return model.Item{}, errors.New("missing public release link")
	}
	item := model.Item{ListingOnly: true, ID: id, Title: title, PageURL: ext, Size: parseSize(kinoUnits.Replace(nodeText(cells[2])))}
	// The date of the Keepers' last peer observation is not provided.
	seedText := strings.Join(strings.Fields(blockText(cells[3])), " ")
	if m := keeperSeeds.FindStringSubmatch(seedText); m != nil {
		item.Seeds = number(m[1])
	} else if !strings.Contains(seedText, "без сида") {
		if strings.Contains(strings.ToLower(seedText), "не зарегистрирован") {
			return model.Item{}, nil
		}
		return model.Item{}, errors.New("unrecognized release status")
	}
	parts := strings.Split(title, " / ")
	item.Title = parts[0]
	for i, part := range parts {
		if i >= 2 && i+2 < len(parts) && keeperYear.MatchString(part) && keeperCodec.MatchString(parts[i+2]) {
			item.Title = strings.Join(parts[:i-1], " / ")
			for _, name := range separator.Split(parts[i+1], -1) {
				if name = strings.TrimSpace(name); name != "" {
					item.Readers = addUnique(item.Readers, name)
				}
			}
			break
		}
	}
	if author, book, ok := strings.Cut(item.Title, " - "); ok {
		item.Author, item.Title = author, book
	}
	c := candidate{title: strings.Join(parts, "\n")}
	for _, part := range parts[1:] {
		tag := strings.TrimSpace(part)
		name := strings.TrimSuffix(strings.ToLower(strings.Trim(tag, "[]")), " язык")
		if foreignLanguageNames()[name] || hasForeignListingTag("["+tag+"]") {
			return model.Item{}, nil
		}
		if russianValue.MatchString(tag) {
			c.languages = append(c.languages, tag)
		}
	}
	if !c.russian("", false) {
		if !c.languageUnspecified("") {
			return model.Item{}, nil
		}
		item.Details = map[string]any{"language_unverified": true}
	}
	return item, nil
}
