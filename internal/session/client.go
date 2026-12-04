package session

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"time"
)

func allowed(u *url.URL, host string) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && (strings.EqualFold(u.Host, host) || strings.EqualFold(u.Host, host+":443"))
}

// Client returns a copy. Existing clients see logouts and subsequent logins.
// The session transport only dispatches requests to the tracker's exact HTTPS origin.
func (m *Manager) Client(ctx context.Context, id string, base *http.Client) (*http.Client, error) {
	t := m.trackers[id]
	if t == nil {
		return nil, errSource
	}
	if _, err := m.Status(ctx, id); err != nil {
		return nil, err
	}
	if base == nil {
		base = http.DefaultClient
	}
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	c := *base
	c.Jar = nil
	c.Transport = &transportWithSession{manager: m, tracker: t, next: transport}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !allowed(req.URL, t.host) {
			return errDestination
		}
		if len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &c, nil
}

type transportWithSession struct {
	manager *Manager
	tracker *tracker
	next    http.RoundTripper
}

func (tr *transportWithSession) RoundTrip(req *http.Request) (*http.Response, error) {
	t := tr.tracker
	if !allowed(req.URL, t.host) || req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, errDestination
	}
	r := req.Clone(req.Context())
	r.Header.Del("Cookie")
	t.mu.Lock()
	generation := t.generation
	now := time.Now()
	var jar *cookiejar.Jar
	for _, c := range t.cookies {
		if !c.valid(t.host, now) {
			continue
		}
		if jar == nil {
			jar, _ = cookiejar.New(nil)
		}
		jar.SetCookies(r.URL, []*http.Cookie{{Name: c.Name, Value: c.Value, Path: c.Path, Secure: c.Secure}})
	}
	active := jar != nil
	if !active {
		if t.guest == nil {
			t.guest, _ = cookiejar.New(nil)
		}
		jar = t.guest
	}
	t.mu.Unlock()
	for _, c := range jar.Cookies(r.URL) {
		r.AddCookie(c)
	}
	resp, err := tr.next.RoundTrip(r)
	if err != nil {
		return resp, err
	}
	changes := slices.DeleteFunc(resp.Cookies(), func(c *http.Cookie) bool { return unrelatedCookie(c.Name) })
	if len(changes) > 0 {
		t.mu.Lock()
		if t.generation == generation {
			if active {
				err = tr.apply(r.URL, changes, time.Now())
			} else {
				// A tracker may issue a guest cookie on its search form and
				// require it for the subsequent POST or download.
				changes = slices.DeleteFunc(changes, func(c *http.Cookie) bool {
					return c.Domain != "" && !strings.EqualFold(strings.TrimPrefix(c.Domain, "."), t.host)
				})
				jar.SetCookies(r.URL, changes)
			}
		}
		t.mu.Unlock()
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
	}
	return resp, nil
}

// apply merges only the Set-Cookie fields from this response. Concurrent
// responses for different paths therefore keep each other's updates.
func (tr *transportWithSession) apply(u *url.URL, changes []*http.Cookie, now time.Time) error {
	t := tr.tracker
	next := slices.Clone(t.cookies)
	for _, c := range changes {
		path := c.Path
		if !strings.HasPrefix(path, "/") {
			path = "/"
			if i := strings.LastIndex(u.Path, "/"); i > 0 {
				path = u.Path[:i]
			}
		}
		domain := c.Domain
		if domain == "" {
			domain = t.host
		}
		candidate := savedCookie{Name: c.Name, Value: c.Value, Domain: domain, Path: path, Secure: c.Secure}
		if !candidate.valid(t.host, now) {
			continue
		}
		if !c.Expires.IsZero() {
			candidate.Expires = c.Expires.Unix()
		}
		if c.MaxAge > 0 {
			candidate.Expires = now.Unix() + int64(c.MaxAge)
		}
		next = slices.DeleteFunc(next, func(old savedCookie) bool { return old.Name == c.Name && old.Path == path })
		if c.MaxAge >= 0 && candidate.valid(t.host, now) {
			next = append(next, candidate)
		}
	}
	if slices.Equal(next, t.cookies) {
		return nil
	}
	return tr.manager.save(t, next)
}
