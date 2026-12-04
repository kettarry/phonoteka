package model

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

const nnmCoverCache = "https://nnmstatic.win/forum/image.php"

var (
	youtubePoster        = regexp.MustCompile(`^/vi/[A-Za-z0-9_-]{11}/(?:hq|mq)default\.jpg$`)
	archiveImageHost     = regexp.MustCompile(`^ia[0-9]+\.(?:(?:us|ca)\.)?archive\.org$`)
	archiveItemImage     = regexp.MustCompile(`^/[0-9]+/items/[A-Za-z0-9._-]+/[^/]+$`)
	hostingKartinokImage = regexp.MustCompile(`^/uploads/images/[0-9]{4}/(?:0[1-9]|1[0-2])/[0-9a-f]{32}\.(?:jpg|jpeg|png|webp)$`)
	cdnBunnyImage        = regexp.MustCompile(`^/1/i/[A-Za-z0-9]{2}/[A-Za-z0-9]{27}\.jpg$`)
	legacyRadikal        = regexp.MustCompile(`^https?://(?:a\.radikal\.ru/a[0-9]{2}|s[0-9]{2,3}\.radikal\.ru/i[0-9]{3})/[0-9]{4}/[0-9a-f]{2}/[0-9a-f]{12}\.jpg$`)
	legacyNNMImage       = regexp.MustCompile(`^https?://(?:savepic\.ru/[0-9]{7}|funkyimg\.com/i/[A-Za-z0-9]{5})\.jpg$`)
	imgurCover           = regexp.MustCompile(`^/[A-Za-z0-9]{5,8}\.(?:jpg|jpeg|png|webp)$`)
	fastpicHost          = regexp.MustCompile(`^i[0-9]+\.fastpic\.(ru|org)$`)
	imagebanHost         = regexp.MustCompile(`^i[0-9]+\.imageban\.ru$`)
)

// PublicCoverURL filters source artwork before indexing or displaying it, including
// snapshots read from disk. NNM keeps its own cached copies of externally hosted artwork.
func PublicCoverURL(source, raw string) string {
	if raw == "" || len(raw) > 2048 || strings.Contains(raw, "#") {
		return ""
	}
	target := raw
	query, wrapped := strings.CutPrefix(raw, nnmCoverCache+"?")
	if source == "nnmclub" && wrapped {
		values, err := url.ParseQuery(query)
		if err != nil || len(values) != 1 || len(values["link"]) != 1 {
			return ""
		}
		raw = values.Get("link")
		target = raw
		// The cache key includes the original scheme. Only HTTPS destinations
		// are offered when fetching from the image host itself.
		if rest, ok := strings.CutPrefix(raw, "http://"); ok {
			target = "https://" + rest
		}
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return ""
	}
	if u.Path != path.Clean(u.Path) || strings.ContainsAny(u.Path, "\\?#%\x00\r\n") {
		return ""
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".jpg", ".jpeg", ".png", ".webp":
	default:
		return ""
	}
	host := strings.ToLower(u.Host)
	switch source {
	case "librivox":
		if archiveImageHost.MatchString(host) && archiveItemImage.MatchString(u.Path) {
			return u.String()
		}
		if (host == "archive.org" || host == "www.archive.org") && strings.HasPrefix(u.Path, "/download/") {
			return u.String()
		}
		if host == "librivox.org" && strings.HasPrefix(u.Path, "/wp-content/uploads/") {
			return u.String()
		}
	case "kinozal", "rutor", "rutracker", "nnmclub":
		if (source == "rutor" || source == "rutracker") && host == "s1.hostingkartinok.com" && hostingKartinokImage.MatchString(u.EscapedPath()) {
			return u.String()
		}
		if source == "rutracker" && host == "i.ytimg.com" && youtubePoster.MatchString(u.EscapedPath()) {
			return u.String()
		}
		if source == "rutor" && host == "cdnbunny.org" && cdnBunnyImage.MatchString(u.EscapedPath()) {
			return u.String()
		}
		if source == "rutor" && host == "www.vokrug.tv" && strings.HasPrefix(u.Path, "/pic/news_photo/") {
			return u.String()
		}
		if source == "nnmclub" && host == "i.imgur.com" && imgurCover.MatchString(u.Path) {
			return u.String()
		}
		if source == "kinozal" && host == "kinozal.me" && strings.HasPrefix(u.Path, "/i/poster/") {
			return u.String()
		}
		fastpic := fastpicHost.MatchString(host) && (strings.HasPrefix(u.Path, "/big/") || strings.HasPrefix(u.Path, "/thumb/"))
		imageban := imagebanHost.MatchString(host) && strings.HasPrefix(u.Path, "/out/")
		// Old favourites may contain only a Fastpic or Imageban URL. Other
		// archived files are accepted only in the wrapper published on the NNM post.
		if source == "nnmclub" && (fastpic || imageban || (wrapped && (legacyRadikal.MatchString(raw) || legacyNNMImage.MatchString(raw)))) {
			cached := nnmCoverCache + "?link=" + url.QueryEscape(raw)
			if len(cached) <= 2048 {
				return cached
			}
		}
		if fastpic || imageban {
			return u.String()
		}
	}
	return ""
}
