// Package pornhub extracts the MP4 renditions of a Pornhub video.
//
// The watch page names a get_media URL in its embedded player config; asked
// with the page's cookies, it lists one MP4 per quality. The files are signed
// for the server's IP, so they can be downloaded by the bot only — never handed
// to Telegram or a user as a link.
//
// lux's extractor did the same but asked each file's size with a Referer equal
// to the file URL, which the CDN answers with 404, so every link failed.
package pornhub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
)

const (
	pageURL = "https://www.pornhub.com/view_video.php?viewkey="

	// userAgent is a current desktop Chrome; the site serves it the full page.
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

	requestTimeout = 20 * time.Second
	maxPageSize    = 8 << 20
	maxAPISize     = 1 << 20
)

var (
	reGetMedia = regexp.MustCompile(`"videoUrl":"([^"]*get_media[^"]*)"`)
	reTitle    = regexp.MustCompile(`"video_title":"((?:[^"\\]|\\.)*)"`)
	reDuration = regexp.MustCompile(`"video_duration":"?(\d+)`)
	reImage    = regexp.MustCompile(`"image_url":"([^"]+)"`)
	reViewKey  = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// Texts of the pages Pornhub serves instead of a removed or blocked video.
var unavailableMarkers = []string{
	"This video has been removed",
	"Video has been removed",
	"This video has been disabled",
	"video is unavailable in your country",
	"This video is unavailable",
	"Video has been flagged for verification",
	"This video is private",
}

// ErrNoViewKey is returned for a link that does not name a video.
var ErrNoViewKey = errors.New("couldn't find the viewkey in the link")

// ViewKey returns the video id of a watch or embed link.
func ViewKey(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil {
		return "", ErrNoViewKey
	}
	key := u.Query().Get("viewkey")
	if key == "" {
		// /embed/<key>
		if rest, ok := strings.CutPrefix(u.Path, "/embed/"); ok {
			key = strings.Trim(rest, "/")
		}
	}
	if !reViewKey.MatchString(key) {
		return "", ErrNoViewKey
	}
	return key, nil
}

// Client fetches videos.
type Client struct {
	transport http.RoundTripper
	baseURL   string // watch page URL prefix; tests point it at a local server
}

// New creates a client speaking HTTP/1.1 only.
func New() *Client {
	return &Client{transport: http1Transport(), baseURL: pageURL}
}

// http1Transport is the shared transport's settings with HTTP/2 and ALPN off.
// Measured from the production pod, the site answers 403 to Go's HTTP/2
// client and also to an HTTP/1.1 client whose TLS hello offers ALPN, while a
// hello without ALPN gets the page — it filters on the TLS fingerprint. lux's
// transport, which offered no ALPN, got the page for the same reason.
func http1Transport() *http.Transport {
	tr := util.DefaultTransport().Clone()
	tr.ForceAttemptHTTP2 = false
	// A non-nil empty map is how net/http is told not to negotiate h2.
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	// Clone first sets up HTTP/2 on the shared transport and copies its TLS
	// config with "h2" in the ALPN offer (the server then answered in HTTP/2
	// and every request ended in EOF). Offer no ALPN at all.
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	tr.TLSClientConfig.NextProtos = nil
	return tr
}

type rendition struct {
	Format   string `json:"format"`
	VideoURL string `json:"videoUrl"`
	Quality  any    `json:"quality"` // "720" or 720, depending on the day
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// GetMedia returns one item per MP4 quality, each carrying its size, so the
// caller can pick the best one it can deliver. A removed or region-blocked video
// fails with an error wrapping models.ErrMediaUnavailable.
func (c *Client) GetMedia(ctx context.Context, link string) (*models.Media, error) {
	key, err := ViewKey(link)
	if err != nil {
		return nil, err
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: c.transport, Jar: jar, Timeout: requestTimeout}

	// The canonical page serves language subdomains and mirrors alike.
	page := c.baseURL + key
	html, err := c.get(ctx, client, page, "", maxPageSize)
	if err != nil {
		return nil, fmt.Errorf("load pornhub page: %w", err)
	}

	m := reGetMedia.FindStringSubmatch(html)
	if m == nil {
		for _, marker := range unavailableMarkers {
			if strings.Contains(html, marker) {
				return nil, fmt.Errorf("%w: %s", models.ErrMediaUnavailable, strings.ToLower(marker))
			}
		}
		return nil, errors.New("pornhub page names no media")
	}

	// get_media answers an empty list without the page's cookies.
	body, err := c.get(ctx, client, util.JSONUnescape(m[1]), page, maxAPISize)
	if err != nil {
		return nil, fmt.Errorf("load pornhub media list: %w", err)
	}
	var renditions []rendition
	if err := json.Unmarshal([]byte(body), &renditions); err != nil {
		return nil, fmt.Errorf("decode pornhub media list: %w", err)
	}

	media := &models.Media{Source: models.MediaSourcePornhub, Id: key}
	if t := reTitle.FindStringSubmatch(html); t != nil {
		media.Title = util.JSONUnescape(t[1])
	}
	var duration int
	if d := reDuration.FindStringSubmatch(html); d != nil {
		duration, _ = strconv.Atoi(d[1])
	}
	var thumb string
	if t := reImage.FindStringSubmatch(html); t != nil {
		thumb = util.JSONUnescape(t[1])
	}

	for _, r := range renditions {
		if r.Format != "mp4" || r.VideoURL == "" {
			continue
		}
		media.Items = append(media.Items, &models.MediaItem{
			Id:           key,
			Type:         models.MediaTypeVideo,
			Url:          r.VideoURL,
			Quality:      fmt.Sprint(r.Quality),
			MimeType:     "video/mp4",
			Width:        r.Width,
			Height:       r.Height,
			Duration:     duration,
			ThumbnailUrl: thumb,
			// Not needed by the CDN, but marks the URL as one only this server
			// can fetch: it is signed for the server's IP, so it must not be
			// offered to Telegram or the user as a link.
			DownloadHeaders: map[string]string{"User-Agent": userAgent},
		})
	}
	if len(media.Items) == 0 {
		return nil, errors.New("pornhub listed no mp4 renditions")
	}

	c.fillSizes(ctx, media.Items)

	media.Type = string(models.MediaTypeVideo)
	media.Url = media.Items[0].Url
	return media, nil
}

// fillSizes asks the CDN for each rendition's size. A size it does not report
// stays 0 (unknown); the caller then treats the rendition as a last resort.
func (c *Client) fillSizes(ctx context.Context, items []*models.MediaItem) {
	client := &http.Client{Transport: c.transport, Timeout: requestTimeout}
	var eg errgroup.Group
	for _, item := range items {
		eg.Go(func() error {
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, item.Url, nil)
			if err != nil {
				return nil
			}
			req.Header.Set("User-Agent", userAgent)
			resp, err := client.Do(req)
			if err != nil {
				return nil
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
				item.ContentLength = resp.ContentLength
			}
			return nil
		})
	}
	_ = eg.Wait()
}

func (c *Client) get(ctx context.Context, client *http.Client, link, referer string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%w: the video was not found", models.ErrMediaUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("pornhub returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", err
	}
	return string(body), nil
}
