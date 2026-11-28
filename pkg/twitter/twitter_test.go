package twitter

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
)

func TestTweetID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		link, want string
	}{
		{"https://x.com/btc21000m/status/2126414007179575734/video/1?a=eWh8gtlIGj29iuRAlO8&s=46", "2126414007179575734"},
		{"https://twitter.com/user/status/1683920951807971329", "1683920951807971329"},
		{"https://mobile.twitter.com/user/statuses/1683920951807971329?s=20", "1683920951807971329"},
		{"https://x.com/i/status/1683920951807971329", "1683920951807971329"},
		{"https://x.com/i/web/status/1683920951807971329/photo/2", "1683920951807971329"},
		{"https://x.com/status/user", ""},
		{"https://x.com/user/status/", ""},
		{"https://x.com/user", ""},
		{"", ""},
	}
	for _, tc := range tests {
		got, err := TweetID(tc.link)
		if tc.want == "" {
			if !errors.Is(err, ErrNoTweetID) {
				t.Errorf("TweetID(%q) = %q, %v; want ErrNoTweetID", tc.link, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("TweetID(%q) = %q, %v; want %q", tc.link, got, err, tc.want)
		}
	}
}

// The reference values come from the embed widget's own expression, run in
// Node: ((Number(id) / 1e15) * Math.PI).toString(36).replace(/(0+|\.)/g, ”).
// Post ids are snowflakes (1e17 and up). For a toy id like 1 (a value near
// 3e-15) V8 rounds the last digit differently; the endpoint does not check the
// token, so that is not chased.
func TestToken(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"2126414007179575734": "55kbraxyrbh",
		"20":                  "6dq1a2xwd93",
		"1683920951807971329": "42y6zv7ufp",
		"1491564891001184264": "3m5wjd3g9o",
		"999999999999999999":  "2f9lc2ug9mm",
		"1234567890123456789": "2zqic77uqyk",
		"1585341984679469056": "3uchycv2wqc",
	}
	for id, want := range tests {
		if got := token(id); got != want {
			t.Errorf("token(%s) = %q, want %q", id, got, want)
		}
	}
	if got := token("not-a-number"); got != "" {
		t.Errorf("token of a non-number = %q, want empty", got)
	}
}

func TestPickVariant(t *testing.T) {
	t.Parallel()

	variants := []variant{
		{ContentType: "application/x-mpegURL", URL: "https://video.twimg.com/pl.m3u8"},
		{Bitrate: 632000, ContentType: "video/mp4", URL: "https://video.twimg.com/320.mp4"},
		{Bitrate: 2176000, ContentType: "video/mp4", URL: "https://video.twimg.com/720.mp4"},
		{Bitrate: 950000, ContentType: "video/mp4", URL: "https://video.twimg.com/480.mp4"},
	}

	tests := []struct {
		name     string
		duration int
		want     string
	}{
		{"short video takes the best", 12283, "https://video.twimg.com/720.mp4"},
		{"unknown duration takes the best", 0, "https://video.twimg.com/720.mp4"},
		// 2176kbps x 200s x 1.1 ≈ 60MB > 50MB; 950kbps ≈ 26MB fits.
		{"long video steps down", 200_000, "https://video.twimg.com/480.mp4"},
		// Even 632kbps x 1000s ≈ 87MB: the smallest goes, the size check decides.
		{"nothing fits takes the smallest", 1_000_000, "https://video.twimg.com/320.mp4"},
	}
	for _, tc := range tests {
		got, ok := pickVariant(variants, tc.duration)
		if !ok || got.URL != tc.want {
			t.Errorf("%s: pickVariant = %q, %v; want %q", tc.name, got.URL, ok, tc.want)
		}
	}

	if _, ok := pickVariant(variants[:1], 1000); ok {
		t.Error("pickVariant took an HLS playlist")
	}
}

// syndicationVideo is trimmed from the endpoint's real answer for the reported
// post.
const syndicationVideo = `{"__typename":"Tweet","id_str":"2126414007179575734",
"text":"This girl bought 900,000 Bitcoin in 2009 &amp; held.\n\nMore: https://t.co/abc https://t.co/ZnZJenzihh",
"entities":{"urls":[{"url":"https://t.co/abc","expanded_url":"https://example.com/story"}],"media":[{"url":"https://t.co/ZnZJenzihh"}]},
"mediaDetails":[{"type":"video","media_url_https":"https://pbs.twimg.com/amplify_video_thumb/1/img/a.jpg",
"original_info":{"width":720,"height":1280},
"video_info":{"duration_millis":12283,"variants":[
{"content_type":"application/x-mpegURL","url":"https://video.twimg.com/pl/a.m3u8"},
{"bitrate":632000,"content_type":"video/mp4","url":"https://video.twimg.com/vid/320x568/a.mp4"},
{"bitrate":2176000,"content_type":"video/mp4","url":"https://video.twimg.com/vid/720x1280/a.mp4"}]}}]}`

func newTestClient(t *testing.T, status int, body string) (*Client, *http.Request) {
	t.Helper()
	got := new(http.Request)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r.Clone(r.Context())
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New()
	c.baseURL = srv.URL
	return c, got
}

func TestGetMedia(t *testing.T) {
	t.Parallel()

	t.Run("video post", func(t *testing.T) {
		t.Parallel()
		c, req := newTestClient(t, http.StatusOK, syndicationVideo)

		media, err := c.GetMedia(t.Context(), "https://x.com/btc21000m/status/2126414007179575734/video/1?s=46")
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if q := req.URL.Query(); q.Get("id") != "2126414007179575734" || q.Get("token") != "55kbraxyrbh" {
			t.Errorf("query = %v, want the id and its token", q)
		}
		if media.Source != models.MediaSourceTwitter || len(media.Items) != 1 {
			t.Fatalf("media = %+v, want one X item", media)
		}
		item := media.Items[0]
		if item.Url != "https://video.twimg.com/vid/720x1280/a.mp4" || item.Type != models.MediaTypeVideo || item.MimeType != "video/mp4" {
			t.Errorf("item = %+v, want the best mp4", item)
		}
		if item.Width != 720 || item.Height != 1280 || item.Duration != 12 {
			t.Errorf("dims/duration = %dx%d %ds, want 720x1280 12s", item.Width, item.Height, item.Duration)
		}
		if item.ThumbnailUrl != "https://pbs.twimg.com/amplify_video_thumb/1/img/a.jpg" || len(item.DownloadHeaders) != 0 {
			t.Errorf("item = %+v, want the poster and no download headers", item)
		}
		want := "This girl bought 900,000 Bitcoin in 2009 & held.\n\nMore: https://example.com/story"
		if media.Caption != want {
			t.Errorf("caption = %q, want %q", media.Caption, want)
		}
		if media.Title != "" {
			t.Errorf("title = %q, want none", media.Title)
		}
	})

	t.Run("photos and a gif", func(t *testing.T) {
		t.Parallel()
		c, _ := newTestClient(t, http.StatusOK, `{"__typename":"Tweet","id_str":"1","text":"pics",
"mediaDetails":[
{"type":"photo","media_url_https":"https://pbs.twimg.com/media/A.jpg","original_info":{"width":1200,"height":800}},
{"type":"animated_gif","media_url_https":"https://pbs.twimg.com/tweet_video_thumb/B.jpg","original_info":{"width":480,"height":270},
 "video_info":{"variants":[{"bitrate":0,"content_type":"video/mp4","url":"https://video.twimg.com/tweet_video/B.mp4"}]}},
{"type":"photo","media_url_https":""}]}`)

		media, err := c.GetMedia(t.Context(), "https://x.com/u/status/1")
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if len(media.Items) != 2 || media.Type != string(models.MediaTypePhoto) {
			t.Fatalf("items = %+v, want the photo and the gif", media.Items)
		}
		if p := media.Items[0]; p.Url != "https://pbs.twimg.com/media/A.jpg?name=large" || p.Width != 1200 {
			t.Errorf("photo = %+v, want the large rendition", p)
		}
		if g := media.Items[1]; g.Url != "https://video.twimg.com/tweet_video/B.mp4" || g.Type != models.MediaTypeVideo {
			t.Errorf("gif = %+v, want its mp4", g)
		}
	})

	unavailable := []struct {
		name   string
		status int
		body   string
	}{
		{"deleted", http.StatusNotFound, "<html>Nothing to see here</html>"},
		{"tombstone", http.StatusOK, `{"__typename":"TweetTombstone","tombstone":{"text":{"text":"Age-restricted adult content."}}}`},
		{"empty answer", http.StatusOK, `{}`},
		{"no media", http.StatusOK, `{"__typename":"Tweet","id_str":"1","text":"just text"}`},
		{"only an hls video", http.StatusOK, `{"__typename":"Tweet","id_str":"1","mediaDetails":[{"type":"video","video_info":{"variants":[{"content_type":"application/x-mpegURL","url":"https://v/pl.m3u8"}]}}]}`},
	}
	for _, tc := range unavailable {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, tc.status, tc.body)
			if _, err := c.GetMedia(t.Context(), "https://x.com/u/status/1"); !errors.Is(err, models.ErrMediaUnavailable) {
				t.Fatalf("err = %v, want ErrMediaUnavailable", err)
			}
		})
	}

	t.Run("server error is not final", func(t *testing.T) {
		t.Parallel()
		c, _ := newTestClient(t, http.StatusServiceUnavailable, "")
		_, err := c.GetMedia(t.Context(), "https://x.com/u/status/1")
		if err == nil || errors.Is(err, models.ErrMediaUnavailable) || !strings.Contains(err.Error(), "503") {
			t.Fatalf("err = %v, want a retryable 503", err)
		}
	})

	t.Run("broken json", func(t *testing.T) {
		t.Parallel()
		c, _ := newTestClient(t, http.StatusOK, `{"__typename":`)
		if _, err := c.GetMedia(t.Context(), "https://x.com/u/status/1"); err == nil || errors.Is(err, models.ErrMediaUnavailable) {
			t.Fatalf("err = %v, want a decode error", err)
		}
	})

	t.Run("link without a post id", func(t *testing.T) {
		t.Parallel()
		c, _ := newTestClient(t, http.StatusOK, syndicationVideo)
		if _, err := c.GetMedia(t.Context(), "https://x.com/btc21000m"); !errors.Is(err, ErrNoTweetID) {
			t.Fatalf("err = %v, want ErrNoTweetID", err)
		}
	})
}
