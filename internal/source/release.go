package source

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/text/language/display"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/text/language"
)

type candidate struct {
	id, title, card, torrent, description string
	coverURL                              string
	attrs                                 map[string]string
	languages, audioLanguages             []string
	seeds, size                           *int64
	observed                              *float64
}

var labels = map[string]string{
	"genre":    `жанр|тип(?: издания)?|формат`,
	"audio":    `язык (?:аудиокниги|аудиодорожки|озвучки|записи|аудио|начитки)|(?:audio|spoken|narration) language`,
	"language": `язык|language`,
	"reader":   `исполнител[ьи]|чтец(?:ы)?|(?:текст )?чита(?:ет|ют)|озвучива(?:ет|ют)|narrators?|read by`,
	"author":   `автор(?:ы| книги| произведения)?|authors?`,
	"duration": `продолжительность|время звучания|длительность|duration`,
	"seeds":    `сиды|сидов|раздают|seeders`,
}
var (
	allLabels  = regexp.MustCompile(`(?i)(?:` + strings.Join([]string{labels["genre"], labels["audio"], labels["language"], labels["reader"], labels["author"], labels["duration"], labels["seeds"]}, "|") + `)[ \t]*:`)
	fieldStart = func() map[string]*regexp.Regexp {
		m := map[string]*regexp.Regexp{}
		for k, p := range labels {
			m[k] = regexp.MustCompile(`(?im)(?:^|[\[|(])\s*(?:` + p + `)\s*:\s*([^\n\]|]{1,300})`)
		}
		return m
	}()
	langLabels   = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])((?:` + labels["audio"] + `)|(?:` + labels["language"] + `))[ \t]*:[ \t]*`)
	audioLabel   = regexp.MustCompile(`(?i)^(?:` + labels["audio"] + `)$`)
	russianValue = regexp.MustCompile(`(?i)^(?:русский(?: язык)?|russian|rus|ru|рус)(?:\s*\((?:rus|ru|russian|русский)\))?[.!]?$`)
	russianTag   = regexp.MustCompile(`(?i)\[(?:RUS|RU|РУС)\]`)
	tags         = regexp.MustCompile(`\[([^\[\]]+)\]`)
	wordRE       = regexp.MustCompile(`[\pL\pN]+`)
	foreignTag   = regexp.MustCompile(`(?i)^(en|eng|de|deu|ger|fr|fra|fre|es|spa|uk|ukr|pl|pol|it|ita|english|немецкий|английский|французский)$`)
	spoken       = regexp.MustCompile(`(?im)(?:^|[.!?]\s+)\s*(?:Описание:\s*)?(?:Аудиокнига|Аудиоверсия|Аудиозапись) (?:прочитана|озвучена|записана) на ([^.!?\n]+)`)
	announcement = regexp.MustCompile(`(?im)^\s*Описание:\s*Издатель(?:ский дом|ство)\s+[^\n]{1,100}? представляет [^\n]{0,150}?аудиоверсию книги\s+[^"«\n]{0,100}["«]([^"»\n]{2,180})["»]\.\s+Теперь ([\pL\pN_ -]{2,80}) говорит по-русски[!.]`)
	separator    = regexp.MustCompile(`\s*[,;/|]\s*|\s+и\s+`)
)

func field(s, k string) string {
	m := fieldStart[k].FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(trimNextLabel(m[1]))
}
func trimNextLabel(s string) string {
	if next := allLabels.FindStringIndex(s); next != nil {
		s = s[:next[0]]
	}
	return s
}
func normalized(s string) string {
	return " " + strings.Join(wordRE.FindAllString(strings.ReplaceAll(strings.ToLower(s), "ё", "е"), -1), " ") + " "
}

func hasForeignTag(title string) bool {
	for _, tag := range tags.FindAllStringSubmatch(title, -1) {
		for _, w := range wordRE.FindAllString(tag[1], -1) {
			if foreignTag.MatchString(w) {
				return true
			}
		}
	}
	return false
}

// Trackers use ISO codes and localized names in release tags.
var foreignLanguageNames = sync.OnceValue(func() map[string]bool {
	names := map[string]bool{}
	for _, dict := range []*display.Dictionary{display.Russian, display.English} {
		namer := dict.Languages()
		for _, base := range language.Supported.BaseLanguages() {
			name := strings.ToLower(namer.Name(base))
			if base.String() != "ru" && name != "" && name != base.String() {
				names[name] = true
			}
		}
	}
	return names
})

// A standalone tag or slash-separated list can contain ISO language codes.
// Common audio formats also have spellings that coincide with ISO codes.
func hasForeignListingTag(title string) bool {
	if hasForeignTag(title) {
		return true
	}
	for _, tag := range tags.FindAllStringSubmatch(title, -1) {
		for _, raw := range strings.FieldsFunc(tag[1], func(r rune) bool {
			return r == '/' || r == '+' || r == ',' || r == '|'
		}) {
			code := strings.ToLower(strings.TrimSpace(raw))
			if foreignLanguageNames()[strings.TrimSuffix(code, " язык")] {
				return true
			}
			switch code {
			case "ru", "rus", "aac", "ape", "ogg", "wav", "cbr", "vbr", "dvd", "dts", "pcm":
				continue
			}
			if _, err := language.ParseBase(code); err == nil {
				return true
			}
		}
	}
	return false
}

func publisherRussian(title, text string) bool {
	if hasForeignTag(title) {
		return false
	}
	if declarations := spoken.FindAllStringSubmatch(text, -1); len(declarations) > 0 {
		for _, d := range declarations {
			if !strings.EqualFold(strings.TrimSpace(d[1]), "русском языке") {
				return false
			}
		}
		return true
	}
	for _, m := range announcement.FindAllStringSubmatch(text, -1) {
		work := normalized(m[1])
		if strings.Contains(normalized(title), work) && strings.Contains(work, normalized(m[2])) {
			return true
		}
	}
	return false
}

func (c candidate) languageEvidence(card string) []string {
	audio := append([]string(nil), c.audioLanguages...)
	general := append([]string(nil), c.languages...)
	for _, s := range []string{card, c.description, c.title} {
		for _, m := range langLabels.FindAllStringSubmatchIndex(s, -1) {
			v := s[m[1]:]
			if i := strings.IndexAny(v, "\n\r]|;"); i >= 0 {
				v = v[:i]
			}
			v = strings.Trim(trimNextLabel(v), " ,\t")
			if audioLabel.MatchString(s[m[2]:m[3]]) {
				audio = append(audio, v)
			} else {
				general = append(general, v)
			}
		}
	}
	audio = slices.DeleteFunc(audio, unspecifiedLanguageValue)
	general = slices.DeleteFunc(general, unspecifiedLanguageValue)
	evidence := audio
	if len(evidence) == 0 {
		evidence = general
	}
	return evidence
}

func (c candidate) russian(card string, publisher bool) bool {
	if hasForeignListingTag(c.title) {
		return false
	}
	evidence := c.languageEvidence(card)
	if len(evidence) > 0 {
		for _, v := range evidence {
			if !russianValue.MatchString(strings.TrimSpace(v)) {
				return false
			}
		}
		return true
	}
	return publisher && publisherRussian(c.title, card) || russianTag.MatchString(c.title)
}

func (c candidate) languageUnspecified(card string) bool {
	if hasForeignListingTag(c.title) || spoken.MatchString(card) || catalogForeignLanguage.MatchString(c.title) {
		return false
	}
	return len(c.languageEvidence(card)) == 0
}

func unspecifiedLanguageValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "-", "—", "не указан", "не указано":
		return true
	default:
		return false
	}
}

func (c candidate) unverifiedLanguageItem(card string) model.Item {
	item := c.item(card)
	item.Torrent = ""
	item.PageURL = c.card
	item.Details = map[string]any{"language_unverified": true}
	return item
}

func (c candidate) item(card string) model.Item {
	value := func(k string) string {
		for _, s := range []string{card, c.description + "\n" + c.title} {
			if v := field(s, k); v != "" {
				return v
			}
		}
		return c.attrs[k]
	}
	credits := value("reader")
	if credits == "" {
		credits = c.attrs["narrator"]
	}
	var readers []string
	for _, s := range separator.Split(credits, -1) {
		if name := strings.TrimSpace(s); name != "" {
			readers = addUnique(readers, name)
		}
	}
	return model.Item{ID: c.id, CoverURL: c.coverURL, Title: c.title, Author: value("author"), Duration: value("duration"), Readers: readers, Size: c.size, Seeds: c.seeds, Observed: c.observed, Torrent: c.torrent}
}

type release struct {
	item       model.Item
	reason     string
	cardFailed bool
	err        error
}

// A verified audiobook listing can still identify a release when its detail
// page is gated. Leave downloading to the user on the tracker's page.
func (c candidate) unavailableCard(err error) release {
	r := release{err: err}
	if !hasForeignListingTag(c.title) && c.russian("", false) {
		r.item = c.item("")
		r.item.Torrent = ""
		r.cardFailed = true
	}
	return r
}

type candidateSearch func(context.Context, string, bool) ([]candidate, error)

func trackerSearch(ctx context.Context, query string, readers []string, titleOnly bool, lookup candidateSearch, build func(candidate) release) ([]model.Item, []string, error) {
	var terms []string
	if query != "" {
		terms = []string{query}
	} else {
		for _, r := range readers {
			if r != "" {
				terms = addUnique(terms, r)
			}
		}
	}
	var groups [][]candidate
	var notes []string
	var incomplete error
	for _, t := range terms {
		rows, err := lookup(ctx, t, query == "")
		groups = append(groups, rows)
		if err != nil {
			incomplete = trackerFailure(err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	if titleOnly && len(readers) > 0 {
		notes = append(notes, "Поиск по чтецам частичный: трекер может искать имена только в заголовках.")
	}
	candidates := balanced(groups, func(c candidate) string { return c.id })
	const limit = 50
	if len(candidates) > limit {
		notes = append(notes, "Проверены первые 50 карточек. Уточните запрос для других результатов.")
	}
	var items []model.Item
	reasons := map[string]int{}
	missing := false
	for _, r := range fetchBatch(candidates[:min(limit, len(candidates))], build) {
		if r.err != nil {
			incomplete = trackerFailure(r.err)
			if r.item.ID == "" {
				continue
			}
		}
		if r.cardFailed && incomplete == nil {
			incomplete = publicError("Не все карточки трекера доступны. Повторите поиск.")
		}
		if r.reason != "" {
			reasons[r.reason]++
			continue
		}
		r.item.ListingOnly = r.cardFailed
		items = append(items, r.item)
		missing = missing || (r.item.Torrent == "" && r.item.Details["language_unverified"] != true)
	}
	if len(candidates) > 0 && len(items) == 0 {
		notes = append(notes, fmt.Sprintf("Найдено кандидатов: %d.", len(candidates)))
	}
	for _, k := range []string{"Тип «аудиокнига» не подтверждён", "Русский язык озвучки не подтверждён"} {
		if reasons[k] > 0 {
			notes = append(notes, fmt.Sprintf("%s: %d.", k, reasons[k]))
		}
	}
	if missing {
		notes = append(notes, "Для части записей откройте страницу раздачи, чтобы проверить варианты скачивания.")
	}
	return items, notes, incomplete
}

func trackerFailure(err error) error {
	var login LoginRequired
	if errors.As(err, &login) {
		return login
	}
	var safe publicError
	if errors.As(err, &safe) {
		return safe
	}
	return publicError("Не удалось получить полную выдачу трекера. Повторите поиск.")
}
