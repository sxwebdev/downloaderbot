package parser

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/extractor"
)

type fakeExtractor struct {
	name  string
	hosts []string
}

func (f *fakeExtractor) Name() string    { return f.name }
func (f *fakeExtractor) Hosts() []string { return f.hosts }
func (f *fakeExtractor) Extract(context.Context, string) (*models.Media, error) {
	return &models.Media{}, nil
}

func testRegistry(t *testing.T) *extractor.Registry {
	t.Helper()
	r := extractor.NewRegistry()
	for _, e := range []extractor.Extractor{
		&fakeExtractor{name: "instagram", hosts: []string{"instagram.com"}},
		&fakeExtractor{name: "pornhub", hosts: []string{"pornhub.com"}},
	} {
		if err := r.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestNewService_Providers(t *testing.T) {
	t.Parallel()

	t.Run("unknown name fails the start", func(t *testing.T) {
		t.Parallel()
		_, err := newService(nil, nil, testRegistry(t), []string{"instagram", "instagarm"})
		if err == nil || !strings.Contains(err.Error(), `"instagarm"`) || !strings.Contains(err.Error(), "instagram, pornhub") {
			t.Fatalf("err = %v, want the typo named with the known providers", err)
		}
	})

	t.Run("names are trimmed and case-insensitive", func(t *testing.T) {
		t.Parallel()
		s, err := newService(nil, nil, testRegistry(t), []string{" Instagram ", ""})
		if err != nil {
			t.Fatalf("newService: %v", err)
		}
		if _, err := s.GetLinkInfo(t.Context(), "https://www.instagram.com/reel/ABC/"); err != nil {
			t.Fatalf("GetLinkInfo: %v", err)
		}
	})
}

func TestGetLinkInfo_Providers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		providers    []string
		link         string
		wantDisabled string // provider named in the error
		wantUnsup    bool
	}{
		{name: "enabled", providers: []string{"instagram"}, link: "https://www.instagram.com/reel/ABC/"},
		{name: "supported but disabled", providers: []string{"instagram"}, link: "https://rt.pornhub.com/view_video.php?viewkey=1", wantDisabled: "pornhub"},
		{name: "everything off by default", providers: nil, link: "https://www.instagram.com/reel/ABC/", wantDisabled: "instagram"},
		{name: "unknown site", providers: []string{"instagram", "pornhub"}, link: "https://example.com/video/1", wantUnsup: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := newService(nil, nil, testRegistry(t), tc.providers)
			if err != nil {
				t.Fatalf("newService: %v", err)
			}
			info, err := s.GetLinkInfo(t.Context(), tc.link)

			switch {
			case tc.wantDisabled != "":
				pd, ok := errors.AsType[*ProviderDisabledError](err)
				if !ok || string(pd.Provider) != tc.wantDisabled || !errors.Is(err, ErrProviderDisabled) {
					t.Fatalf("err = %v, want provider %s disabled", err, tc.wantDisabled)
				}
				if pd.Error() != "provider "+tc.wantDisabled+" is disabled" {
					t.Errorf("message = %q", pd.Error())
				}
				if errors.Is(err, ErrUnsupportedLink) {
					t.Error("a disabled provider also reads as unsupported")
				}
			case tc.wantUnsup:
				if !errors.Is(err, ErrUnsupportedLink) || errors.Is(err, ErrProviderDisabled) {
					t.Fatalf("err = %v, want ErrUnsupportedLink", err)
				}
			default:
				if err != nil {
					t.Fatalf("GetLinkInfo: %v", err)
				}
				if info.MediaSource != models.MediaSourceInstagram || info.Extractor == nil {
					t.Errorf("info = %+v", info)
				}
			}
		})
	}
}

// The real registry: every name the bot's own config could carry must be known.
func TestNew_DefaultRegistryNames(t *testing.T) {
	t.Parallel()
	if _, err := newService(nil, nil, extractor.GetRegistry(), []string{"instagram", "tiktok", "twitter", "youtube", "pornhub", "facebook"}); err != nil {
		t.Fatalf("newService: %v", err)
	}
}
