package instagram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"github.com/sxwebdev/downloaderbot/internal/util"
	"github.com/sxwebdev/downloaderbot/pkg/browser"
)

// The Instagram app now shares posts as instagram.com/share/<id> (also
// /share/reel/<id>). The id is not the post's shortcode: the link is a pointer
// that Instagram resolves with a server-side redirect to /p/<shortcode>/.
var (
	// Post pages name themselves in <link rel="canonical"> and og:url. Attribute
	// order is not fixed, so the tag is matched first and the URL read from it.
	reCanonicalTag = regexp.MustCompile(`<link\b[^>]*\brel="canonical"[^>]*>`)
	reOGURLTag     = regexp.MustCompile(`<meta\b[^>]*\bproperty="og:url"[^>]*>`)
	reHrefAttr     = regexp.MustCompile(`\bhref="([^"]+)"`)
	reContentAttr  = regexp.MustCompile(`\bcontent="([^"]+)"`)
)

// pageLoader is the part of browser.Manager the resolver uses.
type pageLoader interface {
	Load(ctx context.Context, url string, opts ...browser.LoadOption) (*browser.Result, error)
}

// ShareResolver turns a share link into the shortcode of the post it points to.
// It first asks over plain HTTP — Instagram answers a logged-out browser
// navigation with a redirect to the post — and loads the link in the headless
// browser only when that answer names no post (a challenge or an error page).
type ShareResolver struct {
	client  *http.Client
	browser pageLoader
}

// NewShareResolver creates a resolver on the shared transport and browser.
func NewShareResolver() *ShareResolver {
	return &ShareResolver{
		client: &http.Client{
			Transport: util.DefaultTransport(),
			Timeout:   httpAttemptTimeout,
			// The redirect target is the answer; following it would download a
			// whole post page only to read the URL we already have.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		browser: browser.Default(),
	}
}

// Resolve returns the shortcode of the post the share link points to.
func (r *ShareResolver) Resolve(ctx context.Context, link string) (string, error) {
	code, httpErr := r.resolveHTTP(ctx, link)
	if httpErr == nil {
		return code, nil
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("resolve share link: %w", httpErr)
	}

	code, err := r.resolveBrowser(ctx, link)
	if err != nil {
		return "", fmt.Errorf("resolve share link: %w (http attempt: %v)", err, httpErr)
	}
	return code, nil
}

// resolveHTTP reads the post from the redirect Instagram answers the share link
// with, or from the canonical URL when it serves the post page directly.
func (r *ShareResolver) resolveHTTP(ctx context.Context, link string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	for k, v := range navigationHeaders {
		req.Header.Set(k, v)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		loc, err := resp.Location()
		if err != nil {
			return "", fmt.Errorf("instagram returned %s without a location", resp.Status)
		}
		if code, ok := shortcodeFromPostURL(loc.String()); ok {
			return code, nil
		}
		return "", fmt.Errorf("instagram redirected to %s, not to a post", loc.Path)
	case resp.StatusCode == http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageSize))
		if err != nil {
			return "", fmt.Errorf("read share page: %w", err)
		}
		if code, ok := shortcodeFromPage(string(body)); ok {
			return code, nil
		}
		return "", errors.New("share page names no post")
	default:
		return "", fmt.Errorf("instagram returned %s", resp.Status)
	}
}

// resolveBrowser loads the share link in the headless browser and reads the post
// from the URL it lands on, or from the page's canonical URL.
func (r *ShareResolver) resolveBrowser(ctx context.Context, link string) (string, error) {
	res, err := r.browser.Load(ctx, link, browser.WithReady(func(html string) bool {
		_, ok := shortcodeFromPage(html)
		return ok
	}))
	if err != nil {
		return "", err
	}
	if code, ok := shortcodeFromPostURL(res.FinalURL); ok {
		return code, nil
	}
	if code, ok := shortcodeFromPage(res.HTML); ok {
		return code, nil
	}
	return "", fmt.Errorf("share link landed on %s, not on a post", res.FinalURL)
}

// shortcodeFromPage reads the shortcode from a post page's canonical URL or
// og:url.
func shortcodeFromPage(html string) (string, bool) {
	for _, tag := range []struct{ tag, attr *regexp.Regexp }{
		{reCanonicalTag, reHrefAttr},
		{reOGURLTag, reContentAttr},
	} {
		t := tag.tag.FindString(html)
		if t == "" {
			continue
		}
		if m := tag.attr.FindStringSubmatch(t); m != nil {
			if code, ok := shortcodeFromPostURL(m[1]); ok {
				return code, true
			}
		}
	}
	return "", false
}

// shortcodeFromPostURL returns the shortcode of a post URL. A login redirect
// carrying the post only in its query (?next=/p/<code>/) and a share URL both
// yield nothing: neither is the post itself.
func shortcodeFromPostURL(raw string) (string, bool) {
	code, err := ExtractShortcodeFromLink(raw)
	return code, err == nil
}
