// Package tiktok extracts downloadable media — a video, or the photos of a
// photo post — from TikTok links.
//
// The post is in the page's server-rendered JSON, which TikTok serves to a plain
// HTTP request: one request takes ~0.8s from the production pod, where rendering
// the page in the headless browser took ~6s. The browser stays as the fallback
// for the case TikTok answers plain HTTP with a challenge instead of the page.
package tiktok

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"

	"github.com/sxwebdev/downloaderbot/internal/metrics"
	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
	"github.com/sxwebdev/downloaderbot/pkg/browser"
)

// httpAttemptTimeout bounds one plain-HTTP page fetch (short-link redirect
// included) so a stalled TikTok response still leaves the browser fallback time
// inside the 10s inline budget.
const httpAttemptTimeout = 5 * time.Second

// maxPageSize caps how much of a post page is read. Real pages are ~0.5MB.
const maxPageSize = 8 << 20

// page is a fetched post page.
type page struct {
	finalURL string // URL after redirects (short links land on /@user/video|photo/<id>)
	html     string
	cookies  string // Cookie header of the visit; the video CDN answers 403 without it
}

type fetcher interface {
	fetch(ctx context.Context, link string) (*page, error)
}

// Client extracts TikTok media.
type Client struct {
	http    fetcher
	browser fetcher
}

// New creates a client that fetches pages over plain HTTP and falls back to the
// shared headless browser.
func New() *Client {
	return &Client{
		http:    &httpFetcher{transport: util.DefaultTransport()},
		browser: &browserFetcher{mgr: browser.Default()},
	}
}

// GetMedia returns the media of the post behind link (short vt./vm.tiktok.com
// links are followed). A post TikTok will not hand out — deleted, region-locked,
// age-restricted, an ad — fails with an error wrapping
// models.ErrMediaUnavailable, at once and without the browser.
//
// TikTok's video CDN answers 403 unless the request carries the visit cookies
// plus a tiktok.com referer, so those go on video items as DownloadHeaders for
// internal/media.Loader.Open. Photos are served without them.
func (c *Client) GetMedia(ctx context.Context, link string) (*models.Media, error) {
	media, err := c.getWith(ctx, c.http, link)
	metrics.ObserveTikTokFetch(metrics.FetchMethodHTTP, err)
	if err == nil || errors.Is(err, models.ErrMediaUnavailable) {
		return media, err
	}
	// The caller's budget is gone; the browser would fail the same way.
	if ctx.Err() != nil {
		return nil, err
	}

	media, fbErr := c.getWith(ctx, c.browser, link)
	metrics.ObserveTikTokFetch(metrics.FetchMethodBrowser, fbErr)
	if fbErr != nil {
		return nil, fmt.Errorf("%w (http attempt: %v)", fbErr, err)
	}
	return media, nil
}

// getWith fetches the post page with f and parses it. A photo post's page holds
// no post data, so its /video/ twin is fetched instead.
func (c *Client) getWith(ctx context.Context, f fetcher, link string) (*models.Media, error) {
	pg, err := f.fetch(ctx, link)
	if err != nil {
		return nil, err
	}

	media, err := parsePage(pg.html, downloadHeaders(pg.cookies))
	if errors.Is(err, errNoItemData) {
		if alt, ok := photoAsVideoURL(pg.finalURL); ok {
			if pg, err = f.fetch(ctx, alt); err != nil {
				return nil, err
			}
			media, err = parsePage(pg.html, downloadHeaders(pg.cookies))
		}
	}
	if err != nil {
		return nil, err
	}
	return media, nil
}

func downloadHeaders(cookies string) map[string]string {
	headers := map[string]string{
		"Referer":    "https://www.tiktok.com/",
		"User-Agent": browser.UserAgent,
	}
	if cookies != "" {
		headers["Cookie"] = cookies
	}
	return headers
}

// httpFetcher loads a page with one plain HTTP request, following redirects, in
// a fresh cookie jar whose cookies become the visit cookies.
type httpFetcher struct {
	transport http.RoundTripper
}

func (f *httpFetcher) fetch(ctx context.Context, link string) (*page, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: f.transport, Jar: jar, Timeout: httpAttemptTimeout}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browser.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tiktok returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageSize))
	if err != nil {
		return nil, fmt.Errorf("read tiktok page: %w", err)
	}

	final := resp.Request.URL
	return &page{
		finalURL: final.String(),
		html:     string(body),
		cookies:  cookieHeader(jar.Cookies(&url.URL{Scheme: "https", Host: final.Host, Path: "/"})),
	}, nil
}

func cookieHeader(cookies []*http.Cookie) string {
	var b []byte
	for i, c := range cookies {
		if i > 0 {
			b = append(b, "; "...)
		}
		b = append(b, c.Name...)
		b = append(b, '=')
		b = append(b, c.Value...)
	}
	return string(b)
}

// pageLoader is the part of browser.Manager the browser fetcher uses.
type pageLoader interface {
	Load(ctx context.Context, url string, opts ...browser.LoadOption) (*browser.Result, error)
}

// browserFetcher renders the page in the shared headless browser.
type browserFetcher struct {
	mgr pageLoader
}

func (f *browserFetcher) fetch(ctx context.Context, link string) (*page, error) {
	res, err := f.mgr.Load(ctx, link, browser.WithReady(hasPostData))
	if err != nil {
		return nil, err
	}
	return &page{finalURL: res.FinalURL, html: res.HTML, cookies: res.CookieHeader()}, nil
}
