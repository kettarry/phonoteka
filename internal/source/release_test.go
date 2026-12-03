package source

import (
	"context"
	"errors"
	"gitlab.com/kettary/media-search/internal/model"
	"strconv"
	"strings"
	"testing"
)

func TestRecordingLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, title, card string
		russian           bool
	}{
		{"audio overrides language", "Книга", "Язык: английский, Язык озвучки: русский", true},
		{"edition conflict", "Книга [RUS]", "Язык озвучки: русский; Audio language: English", false},
		{"unknown", "Былина", "Автор: Русский", false},
		{"publisher recording", "Лунный кот — аудиокнига", "Аудиокнига записана на русском языке.", true},
		{"foreign tag", "Лунный кот [RUS/ENG]", "Аудиокнига записана на русском языке.", false},
		{"uncertain narrator", "Лунный кот", "Аудиокнига записана на русском языке лишь частично.", false},
		{"publisher names title", "Книга — Лунный кот и ларец", "Описание: Издательский дом «Пример» представляет аудиоверсию книги А. Автора «Лунный кот и ларец». Теперь Лунный кот говорит по-русски!", true},
		{"plot language", "Книга — Лунный кот и ларец", "Описание: В финале Лунный кот говорит по-русски.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := candidate{title: tc.title}
			if got := c.russian(tc.card, true); got != tc.russian {
				t.Errorf("%v want %v", got, tc.russian)
			}
		})
	}
}

func TestBalanced(t *testing.T) {
	got := balanced([][]string{{"a", "b", "c", "joint", "joint"}, {"d", "joint", "e"}}, func(s string) string { return s })
	if len(got) != 6 || got[0] != "joint" || got[1] != "a" || got[2] != "d" {
		t.Errorf("order %v", got)
	}
}

func TestTrackerSearchIncompleteResults(t *testing.T) {
	private := errors.New("private upstream token")
	for _, tc := range []struct {
		name                                  string
		lookupErr, cardErr, cardFailed, empty bool
		wantRows                              int
	}{
		{"one of two reader lookups failed", true, false, false, false, 2},
		{"one card failed", false, true, false, false, 1},
		{"one card has only listing metadata", false, false, true, false, 2},
		{"successful empty response", false, false, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, notes, err := trackerSearch(t.Context(), "", []string{"first", "second"}, false, func(_ context.Context, term string, _ bool) ([]candidate, error) {
				if tc.empty {
					return nil, nil
				}
				found := []candidate{{id: term, torrent: term}}
				if term == "second" && tc.lookupErr {
					return found, private
				}
				return found, nil
			}, func(c candidate) release {
				if c.id == "second" && tc.cardErr {
					return release{err: private}
				}
				return release{item: model.Item{ID: c.id, Torrent: c.torrent}, cardFailed: c.id == "second" && tc.cardFailed}
			})
			if len(rows) != tc.wantRows || (err != nil) == tc.empty {
				t.Fatalf("rows %v, error %v", rows, err)
			}
			if err != nil {
				var safe interface{ PublicMessage() string }
				if !errors.As(err, &safe) || strings.Contains(safe.PublicMessage()+err.Error()+strings.Join(notes, " "), private.Error()) {
					t.Fatal("unsafe search error")
				}
			}
		})
	}
}

func TestTrackerSearchFindsBookAfterFirstSixteenCards(t *testing.T) {
	var candidates []candidate
	for i := range 24 {
		candidates = append(candidates, candidate{id: strconv.Itoa(i + 1)})
	}
	items, _, err := trackerSearch(t.Context(), "Гарри Поттер", nil, false, func(context.Context, string, bool) ([]candidate, error) { return candidates, nil }, func(c candidate) release {
		if c.id == "24" {
			return release{item: c.item("")}
		}
		return release{reason: "Тип «аудиокнига» не подтверждён"}
	})
	if err != nil || len(items) != 1 || items[0].ID != "24" {
		t.Fatal(items, err)
	}
}

func TestContradictoryOrEmptyRecordingLanguage(t *testing.T) {
	for _, tc := range []struct {
		title, card        string
		isRussian, unknown bool
	}{
		{"Книга [RUS] [Украинский]", "", false, false},
		{"Книга", "Язык озвучки: —\nЯзык: английский", false, false},
		{"Книга", "Язык озвучки: \nЯзык: русский", true, false},
		{"Книга", "Язык озвучки: не указан", false, true},
	} {
		c := candidate{title: tc.title}
		if c.russian(tc.card, false) != tc.isRussian || c.languageUnspecified(tc.card) != tc.unknown {
			t.Errorf("%+v", tc)
		}
	}
}
