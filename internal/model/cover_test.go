package model

import "testing"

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
