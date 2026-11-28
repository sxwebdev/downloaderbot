package tiktok

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
)

// A TikTok post page carries the post in the server-rendered
// __UNIVERSAL_DATA_FOR_REHYDRATION__ JSON, under
// __DEFAULT_SCOPE__["webapp.video-detail"]: a statusCode (non-zero when the post
// is gone or blocked for the viewer) and the item itself.
var reUniversalData = regexp.MustCompile(`(?s)<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__"[^>]*>(.*?)</script>`)

// Legacy markers, used only when a page has no parsable rehydration JSON.
var (
	rePlayAddr     = regexp.MustCompile(`"playAddr":"([^"]+)"`)
	reDownloadAddr = regexp.MustCompile(`"downloadAddr":"([^"]+)"`)
	reDesc         = regexp.MustCompile(`"desc":"((?:[^"\\]|\\.)*)"`)
	reStatusCode   = regexp.MustCompile(`"statusCode":[1-9]`)
	reImagePost    = regexp.MustCompile(`"imagePost":\{"images":\[\{`)
)

// rePhotoPath matches the canonical URL of a photo post. Its page is rendered
// without the item; the same id under /video/ is rendered with it.
var rePhotoPath = regexp.MustCompile(`^/(@[^/]+)/photo/(\d+)`)

// TikTok statusCode values seen on unavailable posts.
const (
	statusItemNotExist   = 10204
	statusCrossBorder    = 10231
	statusMsgCrossBorder = "cross_border_violation"
)

// errNoItemData means the page does not carry the post at all: a challenge, an
// interstitial, or a photo post's /photo/ page.
var errNoItemData = errors.New("tiktok page carries no post data")

type universalData struct {
	DefaultScope struct {
		VideoDetail *videoDetail `json:"webapp.video-detail"`
	} `json:"__DEFAULT_SCOPE__"`
}

type videoDetail struct {
	StatusCode int    `json:"statusCode"`
	StatusMsg  string `json:"statusMsg"`
	ItemInfo   struct {
		ItemStruct *itemStruct `json:"itemStruct"`
	} `json:"itemInfo"`
}

type itemStruct struct {
	ID                  string `json:"id"`
	Desc                string `json:"desc"`
	IsAd                bool   `json:"isAd"`
	IsContentClassified bool   `json:"isContentClassified"`
	Video               struct {
		PlayAddr     string `json:"playAddr"`
		DownloadAddr string `json:"downloadAddr"`
		Width        int    `json:"width"`
		Height       int    `json:"height"`
		Duration     int    `json:"duration"`
		Cover        string `json:"cover"`
	} `json:"video"`
	ImagePost *struct {
		Images []struct {
			ImageURL struct {
				URLList []string `json:"urlList"`
			} `json:"imageURL"`
			ImageWidth  int `json:"imageWidth"`
			ImageHeight int `json:"imageHeight"`
		} `json:"images"`
	} `json:"imagePost"`
}

// parsePage builds the media of the post on a page. headers are the download
// headers a video needs (photos are served without them).
//
// It returns errNoItemData when the page has no post, and an error wrapping
// models.ErrMediaUnavailable when TikTok answered for the post but will not
// hand out its media: those answers are final, no other fetch changes them.
func parsePage(html string, headers map[string]string) (*models.Media, error) {
	m := reUniversalData.FindStringSubmatch(html)
	if m == nil {
		return parseLegacy(html, headers)
	}

	var data universalData
	if err := json.Unmarshal([]byte(m[1]), &data); err != nil {
		return nil, fmt.Errorf("decode tiktok page data: %w", err)
	}
	detail := data.DefaultScope.VideoDetail
	if detail == nil {
		return nil, errNoItemData
	}
	if detail.StatusCode != 0 {
		return nil, statusError(detail.StatusCode, detail.StatusMsg)
	}
	item := detail.ItemInfo.ItemStruct
	if item == nil {
		return nil, errNoItemData
	}

	media := &models.Media{
		Source:  models.MediaSourceTikTok,
		Id:      item.ID,
		Caption: item.Desc,
	}

	if item.ImagePost != nil {
		for _, img := range item.ImagePost.Images {
			u := pickImageURL(img.ImageURL.URLList)
			if u == "" {
				continue
			}
			media.Items = append(media.Items, &models.MediaItem{
				Id:     item.ID,
				Type:   models.MediaTypePhoto,
				Url:    u,
				Width:  img.ImageWidth,
				Height: img.ImageHeight,
			})
		}
		if len(media.Items) > 0 {
			media.Type = string(models.MediaTypePhoto)
			media.Url = media.Items[0].Url
			return media, nil
		}
	}

	videoURL := cmp.Or(item.Video.PlayAddr, item.Video.DownloadAddr)
	if videoURL == "" {
		switch {
		case item.IsContentClassified:
			return nil, fmt.Errorf("%w: the video is age-restricted and TikTok shows it only to signed-in users", models.ErrMediaUnavailable)
		case item.IsAd:
			return nil, fmt.Errorf("%w: TikTok does not hand out the file of an ad video", models.ErrMediaUnavailable)
		default:
			return nil, fmt.Errorf("%w: TikTok returned the video without a playable file", models.ErrMediaUnavailable)
		}
	}

	media.Type = string(models.MediaTypeVideo)
	media.Url = videoURL
	media.Items = []*models.MediaItem{{
		Id:              item.ID,
		Type:            models.MediaTypeVideo,
		Url:             videoURL,
		Width:           item.Video.Width,
		Height:          item.Video.Height,
		Duration:        item.Video.Duration,
		ThumbnailUrl:    item.Video.Cover,
		DownloadHeaders: headers,
	}}
	return media, nil
}

// parseLegacy reads the video from the bare playAddr/downloadAddr keys of a page
// that has no rehydration JSON — the extraction the bot used before the JSON was
// parsed, kept as the last resort.
func parseLegacy(html string, headers map[string]string) (*models.Media, error) {
	var videoURL string
	if m := rePlayAddr.FindStringSubmatch(html); m != nil {
		videoURL = util.JSONUnescape(m[1])
	} else if m := reDownloadAddr.FindStringSubmatch(html); m != nil {
		videoURL = util.JSONUnescape(m[1])
	}
	if videoURL == "" {
		return nil, errNoItemData
	}

	media := &models.Media{
		Source: models.MediaSourceTikTok,
		Type:   string(models.MediaTypeVideo),
		Url:    videoURL,
		Items: []*models.MediaItem{{
			Type:            models.MediaTypeVideo,
			Url:             videoURL,
			DownloadHeaders: headers,
		}},
	}
	if m := reDesc.FindStringSubmatch(html); m != nil {
		media.Caption = util.JSONUnescape(m[1])
	}
	return media, nil
}

// statusError explains a non-zero statusCode of the post.
func statusError(code int, msg string) error {
	switch {
	case code == statusItemNotExist:
		return fmt.Errorf("%w: the video was deleted or never existed", models.ErrMediaUnavailable)
	case code == statusCrossBorder || strings.Contains(msg, statusMsgCrossBorder):
		return fmt.Errorf("%w: TikTok does not show this video in the bot's region", models.ErrMediaUnavailable)
	default:
		return fmt.Errorf("%w: TikTok status %d %q", models.ErrMediaUnavailable, code, msg)
	}
}

// pickImageURL prefers a JPEG variant: Telegram takes JPEG and PNG photos, and
// TikTok sometimes lists HEIC or WebP renditions too.
func pickImageURL(urls []string) string {
	for _, u := range urls {
		if strings.Contains(u, ".jpeg") || strings.Contains(u, ".jpg") {
			return u
		}
	}
	if len(urls) > 0 {
		return urls[0]
	}
	return ""
}

// photoAsVideoURL maps a photo post's /@user/photo/<id> URL to /@user/video/<id>,
// the URL TikTok renders the post's data on. ok is false for any other URL.
func photoAsVideoURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	m := rePhotoPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	return "https://www.tiktok.com/" + m[1] + "/video/" + m[2], true
}

// hasPostData reports whether a page being rendered in the browser already holds
// what parsePage needs — a media URL, a photo set, or a final non-zero status —
// so the browser stops waiting. Like the Instagram predicate it matches
// value-bearing patterns: a short link first renders an interstitial carrying an
// empty "playAddr":"".
func hasPostData(html string) bool {
	return rePlayAddr.MatchString(html) || reImagePost.MatchString(html) || reStatusCode.MatchString(html)
}
