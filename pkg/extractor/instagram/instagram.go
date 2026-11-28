package instagram

import (
	"context"
	"errors"
	"fmt"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/instagram"
)

// shareResolver turns an instagram.com/share/<id> link into a shortcode.
type shareResolver interface {
	Resolve(ctx context.Context, link string) (string, error)
}

// Extractor implements the extractor.Extractor interface for Instagram
type Extractor struct {
	fetcher  instagram.Fetcher
	resolver shareResolver
}

// New creates a new Instagram extractor. It fetches the post page with a single
// browser-like HTTP request and falls back to rendering it in the headless
// Chromium only when that fails: the media JSON is in the server-rendered
// document, so the browser is just the way past a challenge page. The legacy
// GraphQL fetcher remains available via instagram.NewAPIFetcher().
func New() *Extractor {
	return &Extractor{
		fetcher:  instagram.NewFallbackFetcher(instagram.NewHTTPFetcher(), instagram.NewBrowserFetcher()),
		resolver: instagram.NewShareResolver(),
	}
}

// Name returns the extractor name
func (e *Extractor) Name() string {
	return string(models.MediaSourceInstagram)
}

// Hosts returns the supported hosts.
// `www.` / `m.` / `mobile.` prefixes are normalized by the registry, so we only
// list the canonical form here.
func (e *Extractor) Hosts() []string {
	return []string{"instagram.com"}
}

// Extract extracts media from Instagram URL
func (e *Extractor) Extract(ctx context.Context, url string) (*models.Media, error) {
	code, err := instagram.ExtractShortcodeFromLink(url)
	if errors.Is(err, instagram.ErrShareLink) {
		code, err = e.resolver.Resolve(ctx, url)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to extract shortcode: %w", err)
	}

	// Get media data
	media, err := e.fetcher.GetPost(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("failed to get post: %w", err)
	}

	media.RequestUrl = url
	media.Source = models.MediaSourceInstagram

	return media, nil
}
