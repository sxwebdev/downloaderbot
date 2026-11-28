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

	"github.com/tkcrm/mx/logger"
	"gopkg.in/telebot.v3"

	"github.com/sxwebdev/downloaderbot/internal/media"
	"github.com/sxwebdev/downloaderbot/internal/models"
)

// apiCall is one request the bot made to the fake Bot API.
type apiCall struct {
	method    string
	multipart bool              // the bot uploaded bytes
	fields    map[string]string // JSON params or multipart text fields
	files     []string          // multipart file field names
}

// fakeBotAPI records Bot API calls and answers them.
type fakeBotAPI struct {
	mu    sync.Mutex
	calls []apiCall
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
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	// Telegram echoes the sent media; telebot copies it back into the message
	// value it sent and would dereference a missing one.
	msg := `{"message_id":1,"date":0,"chat":{"id":42,"type":"private"},` +
		`"video":{"file_id":"v","width":1,"height":1,"duration":1},"photo":[{"file_id":"p","width":1,"height":1}]}`
	switch {
	case method == "sendChatAction":
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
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

// sizedLoader reports per-URL sizes (missing = HEAD fails) and counts Opens and
// HEADs.
type sizedLoader struct {
	sizes map[string]int64
	mu    sync.Mutex
	opens int
	heads int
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
	l.mu.Lock()
	l.heads++
	l.mu.Unlock()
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

	// v0.5.13 sent Instagram media by URL; it was slower than uploading and was
	// rolled back. The media must be uploaded, without a HEAD first.
	t.Run("instagram video is uploaded with the caption on it", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{sizes: map[string]int64{reelURL: 3 * mb}}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "hello *world", Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}

		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendVideo" || !calls[0].multipart || len(calls[0].files) != 1 {
			t.Fatalf("calls = %+v, want one uploaded sendVideo", calls)
		}
		f := calls[0].fields
		if f["caption"] != "hello *world" || f["parse_mode"] != "" {
			t.Errorf("fields = %v, want the plain caption", f)
		}
		if f["duration"] != "30" || f["width"] != "1080" || f["supports_streaming"] != "true" {
			t.Errorf("fields = %v, want the video metadata", f)
		}
		if loader.opens != 1 || loader.heads != 0 {
			t.Errorf("opens = %d, heads = %d; want one download and no HEAD", loader.opens, loader.heads)
		}
	})

	t.Run("photo is uploaded with the caption on it", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		data := &models.Media{Source: models.MediaSourceTwitter, Caption: "cap", Items: []*models.MediaItem{{Type: models.MediaTypePhoto, Url: photoURL}}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendPhoto" || !calls[0].multipart || calls[0].fields["caption"] != "cap" {
			t.Fatalf("calls = %+v, want one uploaded photo carrying the caption", calls)
		}
	})

	t.Run("caption too long for media goes as its own message", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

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
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		data := &models.Media{Source: models.MediaSourceInstagram, Title: "Title", Caption: "body", Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		if calls := api.mediaCalls(); len(calls) != 1 || calls[0].fields["caption"] != "Title\n\nbody" {
			t.Fatalf("calls = %+v, want one message with title and caption", calls)
		}
	})

	t.Run("no caption sends only the media", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		data := &models.Media{Source: models.MediaSourceInstagram, Items: []*models.MediaItem{reel()}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		if calls := api.mediaCalls(); len(calls) != 1 || calls[0].fields["caption"] != "" {
			t.Fatalf("calls = %+v, want the media alone", calls)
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

	t.Run("album is uploaded with the caption on the first item", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourceInstagram, Caption: "cap", Items: []*models.MediaItem{
			reel(), {Type: models.MediaTypePhoto, Url: photoURL},
		}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}

		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendMediaGroup" || !calls[0].multipart || len(calls[0].files) != 2 {
			t.Fatalf("calls = %+v, want one uploaded album", calls)
		}
		var group []map[string]any
		if err := json.Unmarshal([]byte(calls[0].fields["media"]), &group); err != nil {
			t.Fatalf("media param: %v", err)
		}
		if len(group) != 2 || group[0]["caption"] != "cap" || group[1]["caption"] != "" {
			t.Errorf("media = %v, want the caption on the first item only", group)
		}
		if loader.opens != 2 {
			t.Errorf("opens = %d, want 2", loader.opens)
		}
	})

	t.Run("caption goes on the first album only", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		items := make([]*models.MediaItem, 11)
		for i := range items {
			items[i] = &models.MediaItem{Type: models.MediaTypePhoto, Url: photoURL}
		}
		data := &models.Media{Source: models.MediaSourceTikTok, Caption: "cap", Items: items}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 2 {
			t.Fatalf("calls = %+v, want two albums", calls)
		}
		if !strings.Contains(calls[0].fields["media"], `"caption":"cap"`) || strings.Contains(calls[1].fields["media"], `"caption":"cap"`) {
			t.Errorf("albums = %s / %s, want the caption in the first only", calls[0].fields["media"], calls[1].fields["media"])
		}
	})
}

func TestPickRendition(t *testing.T) {
	t.Parallel()

	q := func(quality string, size int64) *models.MediaItem {
		return &models.MediaItem{Type: models.MediaTypeVideo, Quality: quality, Url: "https://cdn.example/" + quality, ContentLength: size}
	}
	tests := []struct {
		name  string
		items []*models.MediaItem
		want  []string // URLs kept
	}{
		{"best that fits", []*models.MediaItem{q("240", 30*mb), q("720", 90*mb), q("480", 45*mb)}, []string{"https://cdn.example/480"}},
		{"exactly at the limit", []*models.MediaItem{q("480", maxFileSize), q("720", maxFileSize+1)}, []string{"https://cdn.example/480"}},
		{"unknown size before the too-large smallest", []*models.MediaItem{q("720", 90*mb), q("hd", 0)}, []string{"https://cdn.example/hd"}},
		{"none fits takes the smallest", []*models.MediaItem{q("720", 214*mb), q("240", 115*mb), q("480", 160*mb)}, []string{"https://cdn.example/240"}},
		{"single item untouched", []*models.MediaItem{q("720", 90*mb)}, []string{"https://cdn.example/720"}},
		{"carousel kept whole", []*models.MediaItem{
			{Type: models.MediaTypePhoto, Url: "https://cdn.example/1"}, {Type: models.MediaTypeVideo, Url: "https://cdn.example/2"},
		}, []string{"https://cdn.example/1", "https://cdn.example/2"}},
		{"mixed quality and none kept whole", []*models.MediaItem{q("720", mb), {Type: models.MediaTypePhoto, Url: "https://cdn.example/p"}},
			[]string{"https://cdn.example/720", "https://cdn.example/p"}},
	}
	for _, tc := range tests {
		got := pickRendition(tc.items)
		var urls []string
		for _, it := range got {
			urls = append(urls, it.Url)
		}
		if strings.Join(urls, " ") != strings.Join(tc.want, " ") {
			t.Errorf("%s: kept %v, want %v", tc.name, urls, tc.want)
		}
	}
}

func TestProcessGenericMedia_Renditions(t *testing.T) {
	t.Parallel()

	t.Run("one rendition is sent, not an album of all", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		loader := &sizedLoader{}
		h, c := newDeliveryHandler(t, api, loader)

		data := &models.Media{Source: models.MediaSourcePornhub, Title: "t", Items: []*models.MediaItem{
			{Type: models.MediaTypeVideo, Quality: "240", Url: "https://cdn.example/240", ContentLength: 20 * mb},
			{Type: models.MediaTypeVideo, Quality: "480", Url: "https://cdn.example/480", ContentLength: 40 * mb},
			{Type: models.MediaTypeVideo, Quality: "720", Url: "https://cdn.example/720", ContentLength: 80 * mb},
		}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 1 || calls[0].method != "sendVideo" {
			t.Fatalf("calls = %+v, want one sendVideo", calls)
		}
		if loader.opens != 1 {
			t.Errorf("opens = %d, want only the chosen rendition downloaded", loader.opens)
		}
	})

	t.Run("too large ip-bound rendition links the post, not the file", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		post := "https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373"
		file := "https://ev.phncdn.example/720.mp4?ip=1.2.3.4&ipa=1"
		data := &models.Media{Source: models.MediaSourcePornhub, RequestUrl: post, Items: []*models.MediaItem{{
			Type: models.MediaTypeVideo, Quality: "720", Url: file, ContentLength: 214 * mb,
			DownloadHeaders: map[string]string{"User-Agent": "x"},
		}}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		calls := api.mediaCalls()
		if len(calls) != 1 || !strings.Contains(calls[0].fields["text"], post) || strings.Contains(calls[0].fields["text"], file) {
			t.Fatalf("calls = %+v, want the too-large notice linking the post", calls)
		}
	})

	t.Run("too large public file links the file", func(t *testing.T) {
		t.Parallel()
		api := &fakeBotAPI{}
		h, c := newDeliveryHandler(t, api, &sizedLoader{})

		item := reel()
		item.ContentLength = 60 * mb
		data := &models.Media{Source: models.MediaSourceInstagram, RequestUrl: "https://www.instagram.com/reel/X/", Items: []*models.MediaItem{item}}
		if err := h.processGenericMedia(t.Context(), c, data); err != nil {
			t.Fatalf("processGenericMedia: %v", err)
		}
		if calls := api.mediaCalls(); len(calls) != 1 || !strings.Contains(calls[0].fields["text"], reelURL) {
			t.Fatalf("calls = %+v, want the notice linking the file", calls)
		}
	})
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
