package twitter

import (
	"context"
	"fmt"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/twitter"
)

// Extractor implements the extractor.Extractor interface for X (Twitter) posts
// with pkg/twitter, which reads whole MP4 files from X's syndication endpoint.
type Extractor struct {
	client *twitter.Client
}

// New creates a new X extractor.
func New() *Extractor {
	return &Extractor{client: twitter.New()}
}

// Name returns the extractor name.
func (e *Extractor) Name() string {
	return string(models.MediaSourceTwitter)
}

// Hosts returns the supported hosts (`www.`/`mobile.` are normalized away by
// the registry).
func (e *Extractor) Hosts() []string {
	return []string{"twitter.com", "x.com"}
}

// Extract extracts the media of an X post.
func (e *Extractor) Extract(ctx context.Context, url string) (*models.Media, error) {
	media, err := e.client.GetMedia(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("failed to get x media: %w", err)
	}
	media.RequestUrl = url
	return media, nil
}
