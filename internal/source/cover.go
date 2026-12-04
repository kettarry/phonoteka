package source

import (
	"net/url"

	"github.com/kettarry/phonoteka/internal/model"
	"golang.org/x/net/html"
)

// Some releases still list HTTP or relative image URLs. Resolve them against
// the known card origin and use HTTPS for the actual artwork request.
func coverURL(source, card, raw string) string {
	base, err := url.Parse(card)
	if err != nil {
		return ""
	}
	u, err := base.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Scheme == "http" {
		u.Scheme = "https"
	}
	return model.PublicCoverURL(source, u.String())
}

// The lead illustration belongs to the release. Later images can be unrelated
// screenshots, badges or scans even when they use the same image host.
func leadCover(source, card string, post *html.Node) string {
	for n := range post.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch {
		case n.Data == "var" && hasClass(n, "postImg"):
			return coverURL(source, card, attr(n, "title"))
		case n.Data == "img":
			return coverURL(source, card, attr(n, "src"))
		}
	}
	return ""
}
