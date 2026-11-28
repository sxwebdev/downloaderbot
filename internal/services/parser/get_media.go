package parser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/sxwebdev/downloaderbot/internal/metrics"
	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
	"github.com/sxwebdev/downloaderbot/pkg/extractor"
	// Import extractor packages to register them
	_ "github.com/sxwebdev/downloaderbot/pkg/extractor/instagram"
	_ "github.com/sxwebdev/downloaderbot/pkg/extractor/lux"
	_ "github.com/sxwebdev/downloaderbot/pkg/extractor/youtube"
)

var (
	// ErrUnsupportedLink is returned for a link no extractor handles.
	ErrUnsupportedLink = errors.New("this link is not supported")
	// ErrProviderDisabled is matched by a *ProviderDisabledError.
	ErrProviderDisabled = errors.New("provider is disabled")
)

// ProviderDisabledError is returned for a link of a supported provider that is
// not in the config's enabled_providers.
type ProviderDisabledError struct {
	Provider models.MediaSource
}

func (e *ProviderDisabledError) Error() string {
	return fmt.Sprintf("provider %s is disabled", e.Provider)
}

func (e *ProviderDisabledError) Is(target error) bool { return target == ErrProviderDisabled }

type GetLinkInfoResponse struct {
	RequestLink string
	MediaSource models.MediaSource
	Url         *url.URL
	Extractor   extractor.Extractor
}

func (s *Service) GetLinkInfo(ctx context.Context, link string) (GetLinkInfoResponse, error) {
	if err := ctx.Err(); err != nil {
		return GetLinkInfoResponse{}, err
	}

	if !util.IsValidUrl(link) {
		return GetLinkInfoResponse{}, fmt.Errorf("received invalid link")
	}

	// Convert link to URL object
	uri, err := url.ParseRequestURI(link)
	if err != nil {
		return GetLinkInfoResponse{}, fmt.Errorf("failed to parse link %s: %w", link, err)
	}

	ext, err := s.registry.GetByURL(link)
	if err != nil {
		return GetLinkInfoResponse{}, fmt.Errorf("%w: %w", ErrUnsupportedLink, err)
	}

	source := models.MediaSource(ext.Name())
	if !s.enabled[source] {
		return GetLinkInfoResponse{}, &ProviderDisabledError{Provider: source}
	}

	return GetLinkInfoResponse{
		RequestLink: link,
		MediaSource: source,
		Url:         uri,
		Extractor:   ext,
	}, nil
}

func (s *Service) GetMedia(ctx context.Context, linkInfo GetLinkInfoResponse) (*models.Media, error) {
	if linkInfo.Extractor == nil {
		return nil, fmt.Errorf("no extractor available for this source")
	}

	source := string(linkInfo.MediaSource)
	start := time.Now()
	media, err := linkInfo.Extractor.Extract(ctx, linkInfo.RequestLink)
	metrics.ObserveExtractionAttempt(source, start, err)
	if err != nil {
		return nil, fmt.Errorf("failed to get media from source: %w", err)
	}

	return media, nil
}
