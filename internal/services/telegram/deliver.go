package telegram

import (
	"context"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sync/errgroup"
	"gopkg.in/telebot.v3"

	"github.com/sxwebdev/downloaderbot/internal/models"
)

// Media is fastest to deliver when Telegram fetches it from the source CDN
// itself: the bot then neither downloads the file nor uploads it again, and the
// message goes out as soon as Telegram has the file. The Bot API takes files by
// URL up to 5MB for photos and 20MB for anything else; bigger ones, and any URL
// Telegram fails to fetch, are uploaded by the bot as before.

// urlDeliverySources are the sources whose media URLs Telegram is known to fetch:
// Instagram's CDN already serves the bot's inline results. Extend it only with a
// source whose URLs Telegram has been seen fetching.
var urlDeliverySources = map[models.MediaSource]bool{
	models.MediaSourceInstagram: true,
}

// maxURLPhotoSize is the Bot API limit for a photo Telegram fetches by URL.
const maxURLPhotoSize = 5 * 1024 * 1024

// maxMediaCaption is Telegram's limit for a media caption, in UTF-16 code units
// (the unit the Bot API counts message lengths in).
const maxMediaCaption = 1024

// chatActionInterval re-sends the chat action before Telegram's 5-second
// display window runs out.
const chatActionInterval = 4 * time.Second

// urlFor returns the URL Telegram can fetch item from itself, or "" when the
// bot has to upload it: a source not known to work by URL, a URL that needs
// download headers, a size over the URL limit, or a size the CDN does not report.
func (s *handler) urlFor(ctx context.Context, source models.MediaSource, item *models.MediaItem) string {
	if !urlDeliverySources[source] {
		return ""
	}
	u, ok := s.loader.DirectURL(item)
	if !ok {
		return ""
	}

	size := item.ContentLength
	if size <= 0 {
		var err error
		if size, err = s.loader.ContentLength(ctx, item); err != nil {
			return ""
		}
	}
	limit := int64(maxURLFileSize)
	if item.Type.IsPhoto() {
		limit = maxURLPhotoSize
	}
	if size <= 0 || size > limit {
		return ""
	}
	return u
}

// urlAlbum builds an album Telegram fetches entirely by URL, with caption on the
// first item, or nil when any item has to be uploaded.
func (s *handler) urlAlbum(ctx context.Context, source models.MediaSource, items []*models.MediaItem, caption string) telebot.Album {
	if !urlDeliverySources[source] {
		return nil
	}

	urls := make([]string, len(items))
	var eg errgroup.Group
	eg.SetLimit(5)
	for i, item := range items {
		eg.Go(func() error {
			urls[i] = s.urlFor(ctx, source, item)
			return nil
		})
	}
	_ = eg.Wait()

	album := make(telebot.Album, 0, len(items))
	for i, item := range items {
		if urls[i] == "" {
			return nil
		}
		itemCaption := ""
		if i == 0 {
			itemCaption = caption
		}
		msg := messageFromItem(item, telebot.FromURL(urls[i]), itemCaption)
		if msg == nil {
			return nil
		}
		album = append(album, msg)
	}
	return album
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
