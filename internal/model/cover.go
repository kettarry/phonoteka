package model

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

var (
	imgurCover   = regexp.MustCompile(`^/[A-Za-z0-9]{5,8}\.(?:jpg|jpeg|png|webp)$`)
	fastpicHost  = regexp.MustCompile(`^i[0-9]+\.fastpic\.(ru|org)$`)
	imagebanHost = regexp.MustCompile(`^i[0-9]+\.imageban\.ru$`)
)

// PublicCoverURL filters source artwork before indexing or displaying it, including
// snapshots read from disk. Only direct, public image files may leave the helper.
func PublicCoverURL(source, raw string) string {
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(raw)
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
		if (host == "archive.org" || host == "www.archive.org") && strings.HasPrefix(u.Path, "/download/") {
			return u.String()
		}
		if host == "librivox.org" && strings.HasPrefix(u.Path, "/wp-content/uploads/") {
			return u.String()
		}
	case "kinozal", "rutor", "rutracker", "nnmclub":
		if source == "rutor" && host == "www.vokrug.tv" && strings.HasPrefix(u.Path, "/pic/news_photo/") {
			return u.String()
		}
		if source == "nnmclub" && host == "i.imgur.com" && imgurCover.MatchString(u.Path) {
			return u.String()
		}
		if source == "kinozal" && host == "kinozal.me" && strings.HasPrefix(u.Path, "/i/poster/") {
			return u.String()
		}
		if fastpicHost.MatchString(host) && (strings.HasPrefix(u.Path, "/big/") || strings.HasPrefix(u.Path, "/thumb/")) {
			return u.String()
		}
		if imagebanHost.MatchString(host) && strings.HasPrefix(u.Path, "/out/") {
			return u.String()
		}
	}
	return ""
}
