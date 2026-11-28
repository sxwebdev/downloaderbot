package pornhub

import (
	"context"
	"fmt"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/pornhub"
)

// Extractor implements the extractor.Extractor interface for Pornhub with
// pkg/pornhub.
type Extractor struct {
	client *pornhub.Client
}

// New creates a new Pornhub extractor.
func New() *Extractor {
	return &Extractor{client: pornhub.New()}
}

// Name returns the extractor name.
func (e *Extractor) Name() string {
	return string(models.MediaSourcePornhub)
}

// Hosts returns the supported hosts. Language subdomains (rt., de., ...) reach
// the extractor through the registry's parent-domain lookup.
func (e *Extractor) Hosts() []string {
	return []string{"pornhub.com", "pornhub.org"}
}

// Extract extracts the renditions of a Pornhub video.
func (e *Extractor) Extract(ctx context.Context, url string) (*models.Media, error) {
	media, err := e.client.GetMedia(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("failed to get pornhub media: %w", err)
	}
	media.RequestUrl = url
	return media, nil
}
