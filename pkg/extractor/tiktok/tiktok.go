package tiktok

import (
	"context"
	"fmt"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/tiktok"
)

// Extractor implements the extractor.Extractor interface for TikTok with
// pkg/tiktok: the server-rendered post page over plain HTTP, the headless
// browser as the fallback past anti-bot, where the lux-based extractor fails.
type Extractor struct {
	client *tiktok.Client
}

// New creates a new TikTok extractor.
func New() *Extractor {
	return &Extractor{client: tiktok.New()}
}

// Name returns the extractor name.
func (e *Extractor) Name() string {
	return string(models.MediaSourceTikTok)
}

// Hosts returns the supported hosts, including the short-link domains
// (vt./vm.) which are not normalized away by the registry.
func (e *Extractor) Hosts() []string {
	return []string{"tiktok.com", "vt.tiktok.com", "vm.tiktok.com"}
}

// Extract extracts media from a TikTok URL.
func (e *Extractor) Extract(ctx context.Context, url string) (*models.Media, error) {
	media, err := e.client.GetMedia(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("failed to get tiktok media: %w", err)
	}

	media.RequestUrl = url
	media.Source = models.MediaSourceTikTok

	return media, nil
}
