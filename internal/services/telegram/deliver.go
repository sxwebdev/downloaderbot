package telegram

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"gopkg.in/telebot.v3"

	"github.com/sxwebdev/downloaderbot/internal/models"
)

// Sending media by URL — Telegram fetching the CDN file itself — was tried for
// Instagram in v0.5.13 and rolled back: on production it took ~1.5s p50 to
// deliver where the bot's own download-and-upload takes ~0.7s, and a URL
// Telegram failed to fetch (WEBPAGE_CURL_FAILED) cost ~17s before the upload
// fallback. Do not re-add it without measuring against the upload path.

// maxMediaCaption is Telegram's limit for a media caption, in UTF-16 code units
// (the unit the Bot API counts message lengths in).
const maxMediaCaption = 1024

// chatActionInterval re-sends the chat action before Telegram's 5-second
// display window runs out.
const chatActionInterval = 4 * time.Second

// pickRendition reduces renditions of one video to the one to send. Items that
// all carry a Quality are alternatives of the same media — lux and Pornhub
// return one per quality — and sending them all made an album of the same video
// in every quality, failing as a whole when one was over the upload limit.
// Items without Quality (a carousel, a photo post) are distinct and kept.
//
// The pick is the largest known size within maxFileSize, else one of unknown
// size, else the smallest (which then gets the too-large notice).
func pickRendition(items []*models.MediaItem) []*models.MediaItem {
	if len(items) < 2 {
		return items
	}
	for _, it := range items {
		if it.Quality == "" {
			return items
		}
	}

	var best, unknown, smallest *models.MediaItem
	for _, it := range items {
		switch {
		case it.ContentLength <= 0:
			if unknown == nil {
				unknown = it
			}
		case it.ContentLength <= maxFileSize:
			if best == nil || it.ContentLength > best.ContentLength {
				best = it
			}
		}
		if it.ContentLength > 0 && (smallest == nil || it.ContentLength < smallest.ContentLength) {
			smallest = it
		}
	}
	for _, pick := range []*models.MediaItem{best, unknown, smallest} {
		if pick != nil {
			return []*models.MediaItem{pick}
		}
	}
	return items[:1]
}

// tooLargeNotice is the chat reply for media over the upload limit. It names the
// size and quality when known, and links the file only when anyone can download
// it (fileURL non-empty). It used to fall back to the link the user had sent:
// for a file signed for the server's IP (Pornhub) the "download it from here"
// link only reopened the same page. markdown reports whether the text carries a
// Markdown link.
func tooLargeNotice(item *models.MediaItem, size int64, fileURL string) (text string, markdown bool) {
	kind := "file"
	switch {
	case item.Type.IsVideo():
		kind = "video"
	case item.Type.IsPhoto():
		kind = "photo"
	}

	var b strings.Builder
	if size > 0 {
		fmt.Fprintf(&b, "the %s is %.1fMB", kind, float64(size)/(1024*1024))
		if item.Quality != "" {
			fmt.Fprintf(&b, " (%s)", qualityLabel(item.Quality))
		}
	} else {
		fmt.Fprintf(&b, "the %s is larger than %dMB", kind, maxFileSize/(1024*1024))
	}
	fmt.Fprintf(&b, ".\ntelegram allows bots to send files up to %dMB", maxFileSize/(1024*1024))

	if fileURL == "" {
		b.WriteString(", so it can't be sent here")
		return b.String(), false
	}
	fmt.Fprintf(&b, "\nyou can download it [here](%s)", fileURL)
	return b.String(), true
}

// qualityLabel renders a bare height ("240") as "240p".
func qualityLabel(q string) string {
	if q != "" && strings.Trim(q, "0123456789") == "" {
		return q + "p"
	}
	return q
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// rewindAlbum seeks every buffered album file back to its start.
func rewindAlbum(album telebot.Album) {
	for _, m := range album {
		if f := m.MediaFile(); f != nil {
			if sk, ok := f.FileReader.(io.Seeker); ok {
				_, _ = sk.Seek(0, io.SeekStart)
			}
		}
	}
}

// mediaCaption is the text that accompanies the media: the title, then the
// caption.
func mediaCaption(data *models.Media) string {
	text := ""
	if data.Title != "" {
		text = data.Title + "\n\n"
	}
	return text + data.Caption
}

// fitsMediaCaption reports whether text can be a media caption.
func fitsMediaCaption(text string) bool {
	return text != "" && len(utf16.Encode([]rune(text))) <= maxMediaCaption
}

// keepChatAction shows action ("sending video…") in chat right away and keeps
// it up until the returned stop is called, so the user sees the bot working
// from the moment the link arrives. Errors are ignored: the indicator is
// cosmetic.
func (s *handler) keepChatAction(chat telebot.Recipient, action telebot.ChatAction) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(chatActionInterval)
		defer ticker.Stop()
		for {
			_ = s.bot.Notify(chat, action)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

// chatActionFor picks the indicator for a link: YouTube answers with a text list
// of formats, everything else with media.
func chatActionFor(source models.MediaSource) telebot.ChatAction {
	if source == models.MediaSourceYoutube {
		return telebot.Typing
	}
	return telebot.UploadingVideo
}
