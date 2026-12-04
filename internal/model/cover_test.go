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

func TestRuTorHostingKartinokCover(t *testing.T) {
	const cdn = "https://s1.hostingkartinok.com"
	const file = "1cd8f86869727d7b6761e140d52d516e.png"
	const path = "/uploads/images/2022/08/" + file
	for _, tc := range []struct{ source, raw, want string }{
		{"rutor", cdn + path, cdn + path},
		{"rutracker", cdn + path, cdn + path},
		{"nnmclub", cdn + path, ""},
		{"rutor", "https://s1.hostingkartinok.com.example.org" + path, ""},
		{"rutor", cdn + "/uploads/images/2022/13/" + file, ""},
		{"rutor", cdn + "/uploads/images/2022/08/cover.png", ""},
		{"rutor", cdn + "/uploads/images/2022%2F08/" + file, ""},
		{"rutor", cdn + "/user/" + file, ""},
		{"rutor", cdn + path + "?token=private", ""},
	} {
		if got := PublicCoverURL(tc.source, tc.raw); got != tc.want {
			t.Errorf("PublicCoverURL(%q, %q) = %q, want %q", tc.source, tc.raw, got, tc.want)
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

func TestNNMArchivedLeadImages(t *testing.T) {
	const wrapper = "https://nnmstatic.win/forum/image.php?link="
	for _, file := range []string{
		"http://s56.radikal.ru/i154/1706/e0/4f9c46c91e18.jpg",
		"http://savepic.ru/6772394.jpg",
		"https://funkyimg.com/i/2WGEK.jpg",
	} {
		want := wrapper + url.QueryEscape(file)
		if got := PublicCoverURL("nnmclub", wrapper+file); got != want {
			t.Errorf("cached first post image = %q, want %q", got, want)
		}
		if PublicCoverURL("nnmclub", file) != "" || PublicCoverURL("rutor", want) != "" {
			t.Errorf("accepted archived image outside its NNM wrapper: %s", file)
		}
	}
	for _, file := range []string{
		"http://img585.imageshack.us/img585/4903/12881896091vlastelinkol.jpg",
		"http://savepic.ru/account/6772394.jpg", "https://funkyimg.com/i/cover.png",
		"https://funkyimg.com.evil.example/i/2WGEK.jpg", "https://savepic.ru/6772394.jpg?token=secret",
	} {
		if got := PublicCoverURL("nnmclub", wrapper+url.QueryEscape(file)); got != "" {
			t.Errorf("accepted %q: %q", file, got)
		}
	}
}

func TestRuTorCDNBunnyCover(t *testing.T) {
	const host = "https://cdnbunny.org"
	const file = "9iN7uhtL5aoUh9GMkX7i069JY4K.jpg"
	const image = host + "/1/i/9i/" + file
	if got := PublicCoverURL("rutor", image); got != image {
		t.Errorf("cover = %q, want %q", got, image)
	}
	if PublicCoverURL("rutracker", image) != "" {
		t.Fatal("accepted file for unrelated source")
	}
	for _, raw := range []string{
		host + "/user/9i/" + file, host + "/1/i/9i/cover.jpg",
		host + "/1/i/9i%2F" + file, image + "?token=private",
		"https://cdnbunny.org.example/1/i/9i/" + file,
	} {
		if got := PublicCoverURL("rutor", raw); got != "" {
			t.Errorf("accepted %q: %q", raw, got)
		}
	}
}

func TestLibriVoxCoverOnArchiveStorage(t *testing.T) {
	const poster = "https://ia601005.us.archive.org/13/items/LibrivoxCdCoverArt33/dubrovsky_1411.jpg"
	if got := PublicCoverURL("librivox", poster); got != poster {
		t.Fatal(got)
	}
	for _, raw := range []string{
		"https://ia601005.us.archive.org/account/avatar.jpg",
		"https://ia601005.us.archive.org.example.org/13/items/test/cover.jpg",
		"https://ia601005.us.archive.org/13/items/id/a/cover.jpg",
		poster + "?token=abcd",
	} {
		if got := PublicCoverURL("librivox", raw); got != "" {
			t.Fatalf("unexpected cover: %s", got)
		}
	}
	if got := PublicCoverURL("rutracker", poster); got != "" {
		t.Fatal(got)
	}
}

func TestRuTrackerYouTubeFirstPostImage(t *testing.T) {
	const poster = "https://i.ytimg.com/vi/3YwgJ8FbMu0/hqdefault.jpg"
	if PublicCoverURL("rutracker", poster) != poster || PublicCoverURL("rutor", poster) != "" {
		t.Fatal("wrong sources for YouTube poster")
	}
	for _, raw := range []string{
		"https://i.ytimg.com/vi/id/hqdefault.jpg",
		"https://i.ytimg.com/vi/3YwgJ8FbMu0/other.jpg",
		"https://i.ytimg.com.evil.test/vi/3YwgJ8FbMu0/hqdefault.jpg",
		poster + "?token=abcd",
	} {
		if got := PublicCoverURL("rutracker", raw); got != "" {
			t.Fatal(got)
		}
	}
}
