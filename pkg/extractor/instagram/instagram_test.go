package instagram

import (
	"context"
	"errors"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
)

type fakeFetcher struct{ code string }

func (f *fakeFetcher) GetPost(_ context.Context, code string) (*models.Media, error) {
	f.code = code
	return &models.Media{Shortcode: code}, nil
}

type fakeResolver struct {
	code  string
	err   error
	links []string
}

func (r *fakeResolver) Resolve(_ context.Context, link string) (string, error) {
	r.links = append(r.links, link)
	return r.code, r.err
}

func TestExtract(t *testing.T) {
	t.Parallel()

	t.Run("share link is resolved before fetching", func(t *testing.T) {
		t.Parallel()
		fetcher := &fakeFetcher{}
		resolver := &fakeResolver{code: "DgNGgooNNEh"}
		e := &Extractor{fetcher: fetcher, resolver: resolver}

		const link = "https://www.instagram.com/share/BAPk412ws8"
		media, err := e.Extract(t.Context(), link)
		if err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if len(resolver.links) != 1 || resolver.links[0] != link {
			t.Errorf("resolver got %q, want [%q]", resolver.links, link)
		}
		if fetcher.code != "DgNGgooNNEh" {
			t.Errorf("fetched %q, want the resolved shortcode", fetcher.code)
		}
		// The user's own link stays the request URL, not the resolved one.
		if media.RequestUrl != link || media.Source != models.MediaSourceInstagram {
			t.Errorf("media = %+v, want RequestUrl %q from instagram", media, link)
		}
	})

	t.Run("post link skips the resolver", func(t *testing.T) {
		t.Parallel()
		fetcher := &fakeFetcher{}
		resolver := &fakeResolver{err: errors.New("resolver must not be used")}
		e := &Extractor{fetcher: fetcher, resolver: resolver}

		if _, err := e.Extract(t.Context(), "https://www.instagram.com/reels/Dfss4zdtdtg/"); err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if len(resolver.links) != 0 {
			t.Errorf("resolver called with %q, want no calls", resolver.links)
		}
		if fetcher.code != "Dfss4zdtdtg" {
			t.Errorf("fetched %q, want Dfss4zdtdtg", fetcher.code)
		}
	})

	t.Run("resolver failure is reported and nothing is fetched", func(t *testing.T) {
		t.Parallel()
		fetcher := &fakeFetcher{}
		resolveErr := errors.New("share page names no post")
		e := &Extractor{fetcher: fetcher, resolver: &fakeResolver{err: resolveErr}}

		_, err := e.Extract(t.Context(), "https://www.instagram.com/share/BAPk412ws8")
		if !errors.Is(err, resolveErr) {
			t.Fatalf("err = %v, want it to wrap %v", err, resolveErr)
		}
		if fetcher.code != "" {
			t.Errorf("fetched %q, want nothing", fetcher.code)
		}
	})
}
