package telegram

import (
	"context"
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
