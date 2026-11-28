package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/tkcrm/mx/logger"
	"gopkg.in/telebot.v3"

	"github.com/sxwebdev/downloaderbot/internal/media"
	appmetrics "github.com/sxwebdev/downloaderbot/internal/metrics"
	"github.com/sxwebdev/downloaderbot/internal/models"
)

// apiCall is one request the bot made to the fake Bot API.
type apiCall struct {
	method    string
	multipart bool              // the bot uploaded bytes
	fields    map[string]string // JSON params or multipart text fields
	files     []string          // multipart file field names
}

// fakeBotAPI records Bot API calls and answers them. failURLSends makes every
// JSON (by-URL) send of media fail the way Telegram does when it cannot fetch
// the file.
type fakeBotAPI struct {
	mu           sync.Mutex
	calls        []apiCall
	failURLSends bool
}

func (f *fakeBotAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	call := apiCall{method: method, fields: map[string]string{}}

	mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt == "multipart/form-data" {
		call.multipart = true
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			data, _ := io.ReadAll(part)
			// telebot names no file, so look for the filename parameter itself.
			if strings.Contains(part.Header.Get("Content-Disposition"), "filename=") {
				call.files = append(call.files, part.FormName())
			} else {
				call.fields[part.FormName()] = string(data)
			}
		}
	} else {
		_ = json.NewDecoder(r.Body).Decode(&call.fields)
	}

	f.mu.Lock()
	f.calls = append(f.calls, call)
	fail := f.failURLSends
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	// Telegram echoes the sent media; telebot copies it back into the message
	// value it sent and would dereference a missing one.
	msg := `{"message_id":1,"date":0,"chat":{"id":42,"type":"private"},` +
		`"video":{"file_id":"v","width":1,"height":1,"duration":1},"photo":[{"file_id":"p","width":1,"height":1}]}`
	switch {
	case method == "sendChatAction":
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	case fail && !call.multipart && method != "sendMessage":
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: failed to get HTTP URL content"}`)
	case method == "sendMediaGroup":
		// One message per album item: telebot copies each back by index.
		var group []json.RawMessage
		_ = json.Unmarshal([]byte(call.fields["media"]), &group)
		msgs := make([]string, len(group))
		for i := range msgs {
			msgs[i] = msg
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":[`+strings.Join(msgs, ",")+`]}`)
	default:
		_, _ = io.WriteString(w, `{"ok":true,"result":`+msg+`}`)
	}
}

// mediaCalls returns the calls other than chat actions.
func (f *fakeBotAPI) mediaCalls() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []apiCall
	for _, c := range f.calls {
		if c.method != "sendChatAction" {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeBotAPI) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

// sizedLoader reports per-URL sizes (missing = HEAD fails) and counts Opens.
type sizedLoader struct {
	sizes map[string]int64
	mu    sync.Mutex
	opens int
}

func (l *sizedLoader) DirectURL(item *models.MediaItem) (string, bool) {
	if len(item.DownloadHeaders) > 0 {
		return "", false
	}
	return item.Url, true
}

func (l *sizedLoader) Open(_ context.Context, item *models.MediaItem) (*media.Content, error) {
	l.mu.Lock()
	l.opens++
	l.mu.Unlock()
	return &media.Content{Body: io.NopCloser(strings.NewReader("bytes of " + item.Url)), ContentLength: 10}, nil
}

func (l *sizedLoader) ContentLength(_ context.Context, item *models.MediaItem) (int64, error) {
	size, ok := l.sizes[item.Url]
	if !ok {
		return 0, errors.New("HEAD failed")
	}
	return size, nil
}

func newDeliveryHandler(t *testing.T, api *fakeBotAPI, loader media.Loader) (*handler, telebot.Context) {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)

	bot, err := telebot.NewBot(telebot.Settings{URL: srv.URL, Token: "test", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	h := &handler{logger: logger.Default(), bot: bot, loader: loader}
	tgCtx := bot.NewContext(telebot.Update{Message: &telebot.Message{ID: 7, Chat: &telebot.Chat{ID: 42, Type: telebot.ChatPrivate}}})
	return h, tgCtx
}

const (
	reelURL  = "https://scontent.cdninstagram.example/reel.mp4"
	photoURL = "https://scontent.cdninstagram.example/photo.jpg"
	mb       = 1024 * 1024
)

func reel() *models.MediaItem {
	return &models.MediaItem{Type: models.MediaTypeVideo, Url: reelURL, Width: 1080, Height: 1920, Duration: 30}
}

func TestProcessGenericMedia_Delivery(t *testing.T) {
	t.Parallel()

	t.Run("instagram video goes by url with the caption on it", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: 3 * mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "hello *world", Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}

		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendVideo" || calls[0].multipart {
			t.Fatalf("calls = %+v, want one JSON sendVideo", calls)
		}
		f := calls[0].fields
		if f["video"] != reelURL || f["caption"] != "hello *world" || f["parse_mode"] != "" {
			t.Errorf("fields = %v, want the URL and the plain caption", f)
		}
		if f["duration"] != "30" || f["width"] != "1080" || f["supports_streaming"] != "true" {
			t.Errorf("fields = %v, want the video metadata", f)
		}
		if loader.opens != 0 {
			t.Errorf("downloaded %d times, want none", loader.opens)
		}
	})

	t.Run("failed url send falls back to an upload", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{failURLSends: true}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: 3 * mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "hi", Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}

		calls := api.mediaCalls()
		if len(calls) != 2 || calls[0].multipart || !calls[1].multipart || calls[1].method != "sendVideo" {
			t.Fatalf("calls = %+v, want a URL sendVideo then an upload", calls)
		}
		if calls[1].fields["caption"] != "hi" || len(calls[1].files) != 1 {
			t.Errorf("upload = %+v, want the file with the caption", calls[1])
		}
	})

	uploads := []struct {
		name   string
		source models.MediaSource
		item   *models.MediaItem
		sizes  map[string]int64
	}{
		{"video over the url limit", models.MediaSourceInstagram, reel(), map[string]int64{reelURL: 21 * mb}},
		{"photo over the url photo limit", models.MediaSourceInstagram, &models.MediaItem{Type: models.MediaTypePhoto, Url: photoURL}, map[string]int64{photoURL: 6 * mb}},
		{"size unknown", models.MediaSourceInstagram, reel(), map[string]int64{}},
		{"size not reported", models.MediaSourceInstagram, reel(), map[string]int64{reelURL: -1}},
		{"source not known to work by url", models.MediaSourceTikTok, &models.MediaItem{Type: models.MediaTypePhoto, Url: photoURL}, map[string]int64{photoURL: mb}},
		{"url needs download headers", models.MediaSourceInstagram, &models.MediaItem{Type: models.MediaTypeVideo, Url: reelURL, DownloadHeaders: map[string]string{"Cookie": "x"}}, map[string]int64{reelURL: mb}},
	}
	for _, tc := range uploads {
		t.Run("upload: "+tc.name, func(t *testing.T) {
			t.Parallel()
			api := &fakeBotAPI{}
			loader := &sizedLoader{sizes: tc.sizes}
			h, c := newDeliveryHandler(t, api, loader)

			data := &models.Media{Source: tc.source, Caption: "cap", Items: []*models.MediaItem{tc.item}}
			if err := h.processGenericMedia(t.Context(), c, data); err != nil {
				t.Fatalf("processGenericMedia: %v", err)
			}
			calls := api.mediaCalls()
			if len(calls) != 1 || !calls[0].multipart || calls[0].fields["caption"] != "cap" {
				t.Fatalf("calls = %+v, want one upload carrying the caption", calls)
			}
		})
	}

	t.Run("caption too long for media goes as its own message", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{sizes: map[string]int64{reelURL: mb}})

		long := strings.Repeat("я", maxMediaCaption+1)
		data := &models.Media{Source: models.MediaSourceInstagram, Caption: long, Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 2 || calls[0].method != "sendVideo" || calls[0].fields["caption"] != "" ||
			calls[1].method != "sendMessage" || calls[1].fields["text"] != long {
			t.Fatalf("calls = %+v, want the video without caption, then the caption", calls)
		}
	})

	t.Run("title and caption share the media caption", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{sizes: map[string]int64{reelURL: mb}})

		data := &models.Media{Source: models.MediaSourceInstagram, Title: "Title", Caption: "body", Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		if calls := api.mediaCalls(); len(calls) != 1 || calls[0].fields["caption"] != "Title\n\nbody" {
			t.Fatalf("calls = %+v, want one message with title and caption", calls)
		}
	})

	t.Run("too large media keeps the caption as a message", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		item := reel()
		item.ContentLength = 60 * mb
		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "cap", Items: []*models.MediaItem{item}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 2 || calls[1].fields["text"] != "cap" {
			t.Fatalf("calls = %+v, want the too-large notice, then the caption", calls)
		}
	})

	t.Run("album goes by url with the caption on the first item", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: 3 * mb, photoURL: mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "cap", Items: []*models.MediaItem{
			reel(), {Type: models.MediaTypePhoto, Url: photoURL},
		}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}

		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendMediaGroup" || calls[0].multipart {
			t.Fatalf("calls = %+v, want one JSON sendMediaGroup", calls)
		}
		var group []map[string]any
		if err := json.Unmarshal([]byte(calls[0].fields["media"]), &group); err != nil {
			t.Fatalf("media param: %v", err)
		}
		if len(group) != 2 || group[0]["media"] != reelURL || group[1]["media"] != photoURL {
			t.Fatalf("media = %v, want both URLs", group)
		}
		if group[0]["caption"] != "cap" || group[1]["caption"] != "" {
			t.Errorf("captions = %v / %v, want the caption on the first item only", group[0]["caption"], group[1]["caption"])
		}
		if loader.opens != 0 {
			t.Errorf("downloaded %d times, want none", loader.opens)
		}
	})

	t.Run("album with an item over the limit is uploaded", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: 25 * mb, photoURL: mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "cap", Items: []*models.MediaItem{
			reel(), {Type: models.MediaTypePhoto, Url: photoURL},
		}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 1 || !calls[0].multipart || len(calls[0].files) != 2 {
			t.Fatalf("calls = %+v, want one uploaded album", calls)
		}
		if !strings.Contains(calls[0].fields["media"], `"caption":"cap"`) {
			t.Errorf("media = %s, want the caption", calls[0].fields["media"])
		}
		if loader.opens != 2 {
			t.Errorf("opens = %d, want 2", loader.opens)
		}
	})

	t.Run("failed url album falls back to an upload", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{failURLSends: true}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: mb, photoURL: mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Items: []*models.MediaItem{
			reel(), {Type: models.MediaTypePhoto, Url: photoURL},
		}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 2 || calls[0].multipart || !calls[1].multipart {
			t.Fatalf("calls = %+v, want a URL album then an uploaded one", calls)
		}
	})
}

// TestURLDeliveryMetric is not parallel: other tests send Instagram media by URL
// and would move the same counters.
func TestURLDeliveryMetric(t *testing.T) {
	ok := func() float64 {
		return testutil.ToFloat64(appmetrics.TelegramURLDeliveries.WithLabelValues("instagram", "video", appmetrics.OutcomeSuccess))
	}
	failed := func() float64 {
		return testutil.ToFloat64(appmetrics.TelegramURLDeliveries.WithLabelValues("instagram", "video", appmetrics.OutcomeFailure))
	}
	data := func() *models.Media {
		return &models.Media{Source: models.MediaSourceInstagram, Items: []*models.MediaItem{reel()}}
	}
	sizes := map[string]int64{reelURL: mb}

	okBefore, failedBefore := ok(), failed()
	h, c := newDeliveryHandler(t, &fakeBotAPI{}, &sizedLoader{sizes: sizes})
	if err := h.processGenericMedia(t.Context(), c, data()); err != nil {
		t.Fatal(err)
	}
	h, c = newDeliveryHandler(t, &fakeBotAPI{failURLSends: true}, &sizedLoader{sizes: sizes})
	if err := h.processGenericMedia(t.Context(), c, data()); err != nil {
		t.Fatal(err)
	}

	if got := ok() - okBefore; got != 1 {
		t.Errorf("url delivery success delta = %v, want 1", got)
	}
	if got := failed() - failedBefore; got != 1 {
		t.Errorf("url delivery failure delta = %v, want 1", got)
	}
}

func TestFitsMediaCaption(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string
		want bool
	}{
		{"empty", "", false},
		{"ascii at the limit", strings.Repeat("a", maxMediaCaption), true},
		{"ascii over the limit", strings.Repeat("a", maxMediaCaption+1), false},
		{"cyrillic at the limit", strings.Repeat("я", maxMediaCaption), true},
		// Emoji outside the BMP take two UTF-16 units each, which is how
		// Telegram counts.
		{"emoji at the limit", strings.Repeat("😀", maxMediaCaption/2), true},
		{"emoji over the limit", strings.Repeat("😀", maxMediaCaption/2+1), false},
	}
	for _, tc := range tests {
		if got := fitsMediaCaption(tc.text); got != tc.want {
			t.Errorf("%s: fitsMediaCaption = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestKeepChatAction(t *testing.T) {
	t.Parallel()
	api := &fakeBotAPI{}
	h, c := newDeliveryHandler(t, api, &sizedLoader{})

	stop := h.keepChatAction(c.Chat(), telebot.UploadingVideo)
	stop()

	if n := api.count("sendChatAction"); n != 1 {
		t.Fatalf("sendChatAction calls = %d, want 1 sent right away", n)
	}
	api.mu.Lock()
	action := api.calls[0].fields["action"]
	api.mu.Unlock()
	if action != string(telebot.UploadingVideo) {
		t.Errorf("action = %q, want %q", action, telebot.UploadingVideo)
	}

	if got := chatActionFor(models.MediaSourceYoutube); got != telebot.Typing {
		t.Errorf("youtube action = %q, want typing", got)
	}
	if got := chatActionFor(models.MediaSourceInstagram); got != telebot.UploadingVideo {
		t.Errorf("instagram action = %q, want upload_video", got)
	}
}
