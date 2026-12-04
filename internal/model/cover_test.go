package model

import (
	"net/url"
	"testing"
)

func TestPublicCoverURLRejectsPrivateOrUnrelatedFiles(t *testing.T) {
	for _, raw := range []string{
		"https://i123.fastpic.org.attacker.test/big/cover.jpg",
		"https://me@i123.fastpic.org/big/cover.jpg",
		"https://i123.fastpic.org:444/big/cover.jpg",
		"https://i123.fastpic.org/big/cover.jpg?signature=test",
		"https://i123.fastpic.org/big/cover.jpg?",
		"https://i123.fastpic.org/big/cover.jpg#fragment",
		"https://i123.fastpic.org/big/../account/avatar.png",
		"https://i123.fastpic.org/account/avatar.png",
		"https://i123.fastpic.org/big/image.svg",
		"http://i123.fastpic.org/big/image.jpg",
		"file:///tmp/image.png",
		"https://127.0.0.1/big/cover.jpg",
		"https://archive.org/download/book/wrong-source.jpg",
	} {
		if got := PublicCoverURL("rutor", raw); got != "" {
			t.Errorf("accepted %q", got)
		}
	}
}

func TestNNMUsesTrackerCache(t *testing.T) {
	const original = "https://i4.fastpic.org/big/2010/1219/3c/65e094305a94bfd18c7036b6d247873c.jpg"
	const oldHTTP = "http://i4.fastpic.org/big/2010/1219/3c/65e094305a94bfd18c7036b6d247873c.jpg"
	const proxy = "https://nnmstatic.win/forum/image.php?link="
	const cached = proxy + "https%3A%2F%2Fi4.fastpic.org%2Fbig%2F2010%2F1219%2F3c%2F65e094305a94bfd18c7036b6d247873c.jpg"
	const imageban = "https://i6.imageban.ru/out/2022/07/17/b837ef2f70c9b858f6f18c85dc831596.webp"
	const radikalA = "https://a.radikal.ru/a41/2101/44/85b48f8537eb.jpg"
	const radikalS = "http://s019.radikal.ru/i633/1507/ec/4cfd28961dea.jpg"
	const oldCached = proxy + "http%3A%2F%2Fi4.fastpic.org%2Fbig%2F2010%2F1219%2F3c%2F65e094305a94bfd18c7036b6d247873c.jpg"
	for _, tc := range []struct{ source, raw, want string }{
		{"nnmclub", imageban, proxy + url.QueryEscape(imageban)},
		{"nnmclub", proxy + imageban, proxy + url.QueryEscape(imageban)},
		{"rutor", imageban, imageban},
		{"nnmclub", proxy + radikalA, proxy + url.QueryEscape(radikalA)},
		{"nnmclub", proxy + url.QueryEscape(radikalS), proxy + url.QueryEscape(radikalS)},
		{"nnmclub", radikalA, ""},
		{"nnmclub", proxy + "https://a.radikal.ru/account/2101/44/85b48f8537eb.jpg", ""},
		{"nnmclub", proxy + "https://s019.radikal.ru.example/a41/2101/44/85b48f8537eb.jpg", ""},
		{"rutor", proxy + radikalA, ""},
		{"nnmclub", original, cached}, // Older search indexes and favourites saved the direct URL.
		{"nnmclub", proxy + original, cached},
		{"nnmclub", cached, cached},
		{"nnmclub", proxy + oldHTTP, oldCached},
		{"nnmclub", oldCached, oldCached},
		{"rutor", original, original},
		{"nnmclub", oldHTTP, ""},
		{"nnmclub", proxy + "https://me@i4.fastpic.org/big/cover.jpg", ""},
		{"nnmclub", proxy + "https://i4.fastpic.org/big/cover.jpg%23private", ""},
		{"nnmclub", proxy + "https://i4.fastpic.org/account/avatar.jpg", ""},
		{"nnmclub", proxy + "https://i4.fastpic.org.example.org/big/cover.jpg", ""},
		{"nnmclub", proxy + original + "&link=" + original, ""},
		{"nnmclub", proxy + original + "#private", ""},
	} {
		if got := PublicCoverURL(tc.source, tc.raw); got != tc.want {
			t.Errorf("PublicCoverURL(%q, %q) = %q, want %q", tc.source, tc.raw, got, tc.want)
		}
	}
}
