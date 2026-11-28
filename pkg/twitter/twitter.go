// Package twitter extracts the photos and videos of an X (Twitter) post from the
// syndication endpoint X serves embedded posts from. It answers a plain request
// in ~0.25s with whole MP4 files in several bitrates; lux's scraper only found
// the HLS segments of a video, which cannot be sent as a file.
package twitter

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
)

const syndicationURL = "https://cdn.syndication.twimg.com/tweet-result"

// requestTimeout bounds the syndication request; it answers in ~0.25s.
const requestTimeout = 10 * time.Second

// maxResponseSize caps the syndication JSON; real answers are a few KB.
const maxResponseSize = 4 << 20

// maxVideoSize is what the bot can upload to Telegram. A variant estimated
// above it would only end in a "file too large" notice, so a smaller bitrate
// is picked instead.
const maxVideoSize = 50 * 1024 * 1024

var reTweetID = regexp.MustCompile(`^\d+$`)

// ErrNoTweetID is returned for a link that does not point at a post.
var ErrNoTweetID = errors.New("couldn't find the post id in the link")

// TweetID extracts the post id from /<user>/status/<id>, /i/status/<id>,
// /i/web/status/<id> and the older /statuses/<id>.
func TweetID(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil {
		return "", ErrNoTweetID
	}
	segs := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	for i, seg := range segs {
		if (seg == "status" || seg == "statuses") && i+1 < len(segs) && reTweetID.MatchString(segs[i+1]) {
			return segs[i+1], nil
		}
	}
	return "", ErrNoTweetID
}

// Client reads posts from the syndication endpoint.
type Client struct {
	client  *http.Client
	baseURL string
}

// New creates a client on the shared transport.
func New() *Client {
	return &Client{
		client:  &http.Client{Transport: util.DefaultTransport(), Timeout: requestTimeout},
		baseURL: syndicationURL,
	}
}

type tweet struct {
	Typename string `json:"__typename"`
	IDStr    string `json:"id_str"`
	Text     string `json:"text"`
	Entities struct {
		URLs []struct {
			URL         string `json:"url"`
			ExpandedURL string `json:"expanded_url"`
		} `json:"urls"`
		Media []struct {
			URL string `json:"url"`
		} `json:"media"`
	} `json:"entities"`
	MediaDetails []mediaDetail `json:"mediaDetails"`
}

type mediaDetail struct {
	Type          string `json:"type"` // photo, video, animated_gif
	MediaURLHTTPS string `json:"media_url_https"`
	OriginalInfo  struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"original_info"`
	VideoInfo struct {
		DurationMillis int       `json:"duration_millis"`
		Variants       []variant `json:"variants"`
	} `json:"video_info"`
}

type variant struct {
	Bitrate     int    `json:"bitrate"`
	ContentType string `json:"content_type"`
	URL         string `json:"url"`
}

// GetMedia returns the photos and videos of the post behind link. A deleted,
// protected or age-restricted post, and one without media, fail with an error
// wrapping models.ErrMediaUnavailable.
func (c *Client) GetMedia(ctx context.Context, link string) (*models.Media, error) {
	id, err := TweetID(link)
	if err != nil {
		return nil, err
	}

	q := url.Values{"id": {id}, "token": {token(id)}, "lang": {"en"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: the post was deleted or is not public", models.ErrMediaUnavailable)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("x returned %s", resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read x post: %w", err)
	}
	var t tweet
	if err := json.Unmarshal(body, &t); err != nil {
		return nil, fmt.Errorf("decode x post: %w", err)
	}
	return mediaFromTweet(&t)
}

func mediaFromTweet(t *tweet) (*models.Media, error) {
	// An empty answer or a tombstone stands for a post X will not show
	// logged-out viewers: deleted, protected, age-restricted.
	if t.Typename == "TweetTombstone" || (t.IDStr == "" && t.Text == "" && len(t.MediaDetails) == 0) {
		return nil, fmt.Errorf("%w: X does not show this post without signing in", models.ErrMediaUnavailable)
	}

	media := &models.Media{
		Source:  models.MediaSourceTwitter,
		Id:      t.IDStr,
		Caption: caption(t),
	}
	for _, d := range t.MediaDetails {
		if item := itemFromDetail(d, t.IDStr); item != nil {
			media.Items = append(media.Items, item)
		}
	}
	if len(media.Items) == 0 {
		return nil, fmt.Errorf("%w: the post has no photos or videos", models.ErrMediaUnavailable)
	}
	media.Type = string(media.Items[0].Type)
	media.Url = media.Items[0].Url
	return media, nil
}

func itemFromDetail(d mediaDetail, id string) *models.MediaItem {
	switch d.Type {
	case "photo":
		if d.MediaURLHTTPS == "" {
			return nil
		}
		return &models.MediaItem{
			Id:     id,
			Type:   models.MediaTypePhoto,
			Url:    largePhotoURL(d.MediaURLHTTPS),
			Width:  d.OriginalInfo.Width,
			Height: d.OriginalInfo.Height,
		}
	case "video", "animated_gif":
		v, ok := pickVariant(d.VideoInfo.Variants, d.VideoInfo.DurationMillis)
		if !ok {
			return nil
		}
		return &models.MediaItem{
			Id:           id,
			Type:         models.MediaTypeVideo,
			Url:          v.URL,
			MimeType:     "video/mp4",
			Width:        d.OriginalInfo.Width,
			Height:       d.OriginalInfo.Height,
			Duration:     int(math.Round(float64(d.VideoInfo.DurationMillis) / 1000)),
			ThumbnailUrl: d.MediaURLHTTPS,
		}
	default:
		return nil
	}
}

// pickVariant returns the highest-bitrate MP4 whose estimated size fits what
// the bot can upload, or the smallest MP4 when none is estimated to fit (the
// size check before the upload then decides). HLS playlists are skipped.
func pickVariant(variants []variant, durationMillis int) (variant, bool) {
	var mp4s []variant
	for _, v := range variants {
		if v.ContentType == "video/mp4" && v.URL != "" {
			mp4s = append(mp4s, v)
		}
	}
	if len(mp4s) == 0 {
		return variant{}, false
	}
	slices.SortFunc(mp4s, func(a, b variant) int { return cmp.Compare(b.Bitrate, a.Bitrate) })

	if durationMillis <= 0 {
		return mp4s[0], true
	}
	for _, v := range mp4s {
		// Bitrates are nominal; keep a margin for the container and peaks.
		if estimated := float64(v.Bitrate) / 8 * float64(durationMillis) / 1000 * 1.1; estimated <= maxVideoSize {
			return v, true
		}
	}
	return mp4s[len(mp4s)-1], true
}

// largePhotoURL asks pbs.twimg.com for the "large" rendition (up to 2048px):
// "orig" can exceed what Telegram accepts for a photo.
func largePhotoURL(u string) string {
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "name=large"
}

// caption is the post text without the t.co links of its own media, with
// shortened links expanded and HTML entities decoded.
func caption(t *tweet) string {
	text := t.Text
	for _, m := range t.Entities.Media {
		if m.URL != "" {
			text = strings.ReplaceAll(text, m.URL, "")
		}
	}
	for _, u := range t.Entities.URLs {
		if u.URL != "" && u.ExpandedURL != "" {
			text = strings.ReplaceAll(text, u.URL, u.ExpandedURL)
		}
	}
	return strings.TrimSpace(html.UnescapeString(text))
}

// token reproduces the token X's embed widget sends with a syndication request:
// (id / 1e15 * π) in base 36 with zeros and the point removed. The endpoint
// does not check it today; sending the real value keeps the request looking
// like the widget's if it starts to.
func token(id string) string {
	n, err := strconv.ParseFloat(id, 64)
	if err != nil {
		return ""
	}
	return strings.NewReplacer("0", "", ".", "").Replace(formatBase36(n / 1e15 * math.Pi))
}

// formatBase36 renders a positive float in base 36 the way JavaScript's
// Number.prototype.toString(36) does (V8's DoubleToRadixCString): fraction
// digits stop as soon as they identify the double, rounding the last one.
func formatBase36(value float64) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	integer, fraction := math.Modf(value)

	// Half the distance to the next double: digits below it carry no information.
	delta := max(0.5*(math.Nextafter(value, math.Inf(1))-value), math.Nextafter(0, 1))

	var frac []int
	if fraction >= delta {
		for {
			fraction *= 36
			delta *= 36
			d := int(fraction)
			frac = append(frac, d)
			fraction -= float64(d)
			if (fraction > 0.5 || (fraction == 0.5 && d&1 == 1)) && fraction+delta > 1 {
				// Round up, carrying into the integer part if every digit overflows.
				for {
					i := len(frac) - 1
					if i < 0 {
						integer++
						break
					}
					if frac[i]++; frac[i] < 36 {
						break
					}
					frac = frac[:i]
				}
				break
			}
			if fraction < delta {
				break
			}
		}
	}

	var b strings.Builder
	b.WriteString(strconv.FormatInt(int64(integer), 36))
	if len(frac) > 0 {
		b.WriteByte('.')
		for _, d := range frac {
			b.WriteByte(digits[d])
		}
	}
	return b.String()
}
