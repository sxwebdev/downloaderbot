package tiktok

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
)

// postPage renders a page carrying detail as webapp.video-detail, the way TikTok
// embeds it (slashes in URLs escaped as /). A nil detail renders the scope
// without it, like a photo post's /photo/ page.
func postPage(t *testing.T, detail any) string {
	t.Helper()
	scope := map[string]any{"webapp.app-context": map[string]any{"language": "en"}}
	if detail != nil {
		scope["webapp.video-detail"] = detail
	}
	raw, err := json.Marshal(map[string]any{"__DEFAULT_SCOPE__": scope})
	if err != nil {
		t.Fatal(err)
	}
	data := strings.ReplaceAll(string(raw), "/", `/`)
	return `<html><head><title>TikTok</title></head><body>` +
		`<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__" type="application/json">` + data + `</script></body></html>`
}

func detail(code int, msg string, item map[string]any) map[string]any {
	d := map[string]any{"statusCode": code, "statusMsg": msg}
	if item != nil {
		d["itemInfo"] = map[string]any{"itemStruct": item}
	}
	return d
}

func videoItem(play, download string) map[string]any {
	return map[string]any{
		"id":   "7712918247259229443",
		"desc": "#motive \"quoted\"",
		"video": map[string]any{
			"playAddr": play, "downloadAddr": download,
			"width": 576, "height": 1024, "duration": 28,
			"cover": "https://p16.tiktokcdn.example/cover.jpeg",
		},
	}
}

var testHeaders = map[string]string{"Cookie": "tt_chain_token=abc"}

func TestParsePage(t *testing.T) {
	t.Parallel()

	t.Run("video", func(t *testing.T) {
		t.Parallel()
		media, err := parsePage(postPage(t, detail(0, "", videoItem("https://v16.tiktok.example/play.mp4", "https://v16.tiktok.example/dl.mp4"))), testHeaders)
		if err != nil {
			t.Fatalf("parsePage: %v", err)
		}
		if media.Type != string(models.MediaTypeVideo) || media.Caption != `#motive "quoted"` || len(media.Items) != 1 {
			t.Fatalf("media = %+v, want one video with the caption", media)
		}
		item := media.Items[0]
		if item.Url != "https://v16.tiktok.example/play.mp4" {
			t.Errorf("url = %q, want the playAddr", item.Url)
		}
		if item.Width != 576 || item.Height != 1024 || item.Duration != 28 {
			t.Errorf("dims/duration = %dx%d %ds, want 576x1024 28s", item.Width, item.Height, item.Duration)
		}
		if item.ThumbnailUrl != "https://p16.tiktokcdn.example/cover.jpeg" {
			t.Errorf("thumbnail = %q", item.ThumbnailUrl)
		}
		if item.DownloadHeaders["Cookie"] != "tt_chain_token=abc" {
			t.Errorf("headers = %v, want the visit cookies", item.DownloadHeaders)
		}
	})

	t.Run("video falls back to downloadAddr", func(t *testing.T) {
		t.Parallel()
		media, err := parsePage(postPage(t, detail(0, "", videoItem("", "https://v16.tiktok.example/dl.mp4"))), testHeaders)
		if err != nil {
			t.Fatalf("parsePage: %v", err)
		}
		if media.Items[0].Url != "https://v16.tiktok.example/dl.mp4" {
			t.Errorf("url = %q, want the downloadAddr", media.Items[0].Url)
		}
	})

	t.Run("photo post", func(t *testing.T) {
		t.Parallel()
		item := videoItem("", "")
		item["imagePost"] = map[string]any{"images": []any{
			map[string]any{
				"imageURL":   map[string]any{"urlList": []string{"https://p16.example/1.heic", "https://p16.example/1~tplv-photomode-image.jpeg?x=1"}},
				"imageWidth": 1104, "imageHeight": 1428,
			},
			map[string]any{
				"imageURL":   map[string]any{"urlList": []string{"https://p16.example/2.webp"}},
				"imageWidth": 1080, "imageHeight": 1920,
			},
			map[string]any{"imageURL": map[string]any{"urlList": []string{}}},
		}}
		media, err := parsePage(postPage(t, detail(0, "", item)), testHeaders)
		if err != nil {
			t.Fatalf("parsePage: %v", err)
		}
		if media.Type != string(models.MediaTypePhoto) || len(media.Items) != 2 {
			t.Fatalf("media = %+v, want two photos", media)
		}
		first, second := media.Items[0], media.Items[1]
		if first.Url != "https://p16.example/1~tplv-photomode-image.jpeg?x=1" || first.Width != 1104 || first.Height != 1428 {
			t.Errorf("first = %+v, want the JPEG rendition with its size", first)
		}
		if second.Url != "https://p16.example/2.webp" {
			t.Errorf("second url = %q, want the only rendition", second.Url)
		}
		// Photos are served without cookies; headers would also keep them out of
		// inline results.
		if first.DownloadHeaders != nil || first.Type != models.MediaTypePhoto {
			t.Errorf("first = %+v, want a photo without download headers", first)
		}
	})

	unavailable := []struct {
		name string
		page func(t *testing.T) string
		want string
	}{
		{"region-locked", func(t *testing.T) string { return postPage(t, detail(10231, "cross_border_violation", nil)) }, "region"},
		{"region-locked with classification", func(t *testing.T) string {
			return postPage(t, detail(10222, "content_classification,cross_border_violation", nil))
		}, "region"},
		{"deleted", func(t *testing.T) string { return postPage(t, detail(10204, "item doesn't exist", nil)) }, "deleted"},
		{"other status", func(t *testing.T) string { return postPage(t, detail(10216, "item is private", nil)) }, "10216"},
		{"age-restricted", func(t *testing.T) string {
			item := videoItem("", "")
			item["isContentClassified"] = true
			return postPage(t, detail(0, "", item))
		}, "age-restricted"},
		{"ad", func(t *testing.T) string {
			item := videoItem("", "")
			item["isAd"] = true
			return postPage(t, detail(0, "", item))
		}, "ad video"},
		{"no playable file", func(t *testing.T) string { return postPage(t, detail(0, "", videoItem("", ""))) }, "without a playable file"},
	}
	for _, tc := range unavailable {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parsePage(tc.page(t), testHeaders)
			if !errors.Is(err, models.ErrMediaUnavailable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want ErrMediaUnavailable mentioning %q", err, tc.want)
			}
		})
	}

	t.Run("no post on the page", func(t *testing.T) {
		t.Parallel()
		for name, html := range map[string]string{
			"scope without video-detail": postPage(t, nil),
			"detail without item":        postPage(t, detail(0, "", nil)),
			"no rehydration json":        `<html><body>verifying you are human</body></html>`,
			"interstitial":               `<html><script>{"playAddr":""}</script></html>`,
		} {
			if _, err := parsePage(html, testHeaders); !errors.Is(err, errNoItemData) {
				t.Errorf("%s: err = %v, want errNoItemData", name, err)
			}
		}
	})

	t.Run("legacy page without rehydration json", func(t *testing.T) {
		t.Parallel()
		html := `<script>{"desc":"hi \"there\"","playAddr":"https://v16.example/p.mp4"}</script>`
		media, err := parsePage(html, testHeaders)
		if err != nil {
			t.Fatalf("parsePage: %v", err)
		}
		if media.Items[0].Url != "https://v16.example/p.mp4" || media.Caption != `hi "there"` {
			t.Errorf("media = %+v / %+v", media, media.Items[0])
		}
		if media.Items[0].DownloadHeaders["Cookie"] == "" {
			t.Error("legacy video item has no download headers")
		}
	})

	t.Run("broken json", func(t *testing.T) {
		t.Parallel()
		html := `<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__" type="application/json">{"__DEFAULT_SCOPE__":</script>`
		_, err := parsePage(html, testHeaders)
		if err == nil || errors.Is(err, errNoItemData) || errors.Is(err, models.ErrMediaUnavailable) {
			t.Fatalf("err = %v, want a decode error", err)
		}
	})
}

func TestPhotoAsVideoURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in, want string
		ok       bool
	}{
		{"https://www.tiktok.com/@mesti.dink/photo/7707212852284771602?_r=1&_t=x", "https://www.tiktok.com/@mesti.dink/video/7707212852284771602", true},
		{"https://www.tiktok.com/@user/video/7707212852284771602", "", false},
		{"https://www.tiktok.com/@user/photo/", "", false},
		{"https://vt.tiktok.com/ZSsDrJJUf/", "", false},
		{"", "", false},
	}
	for _, tc := range tests {
		got, ok := photoAsVideoURL(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("photoAsVideoURL(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHasPostData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		html string
		want bool
	}{
		{"interstitial with empty playAddr", `{"playAddr":"","statusCode":0}`, false},
		{"play url", `{"playAddr":"https://v16.example/p.mp4"}`, true},
		{"photo set", `{"imagePost":{"images":[{"imageURL":{}}]}}`, true},
		{"final status", `{"statusCode":10231,"statusMsg":"cross_border_violation"}`, true},
		{"nothing yet", `<html></html>`, false},
	}
	for _, tc := range tests {
		if got := hasPostData(tc.html); got != tc.want {
			t.Errorf("%s: hasPostData = %v, want %v", tc.name, got, tc.want)
		}
	}
}
