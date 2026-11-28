package telegram

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/services/parser"
)

// countingExtractor answers every Extract with errs[call] (the last one repeats)
// and counts the calls.
type countingExtractor struct {
	errs  []error
	calls int
}

func (e *countingExtractor) Name() string    { return "fake" }
func (e *countingExtractor) Hosts() []string { return []string{"fake.example"} }

func (e *countingExtractor) Extract(context.Context, string) (*models.Media, error) {
	err := e.errs[min(e.calls, len(e.errs)-1)]
	e.calls++
	if err != nil {
		return nil, err
	}
	return &models.Media{Items: []*models.MediaItem{{Url: "https://cdn.example/v.mp4"}}}, nil
}

func TestFetchMedia(t *testing.T) {
	t.Parallel()

	unavailable := fmt.Errorf("%w: TikTok does not show this video in the bot's region", models.ErrMediaUnavailable)

	tests := []struct {
		name            string
		errs            []error
		wantCalls       int
		wantErr         bool
		wantUnavailable bool
	}{
		{"unavailable is final at once", []error{unavailable}, 1, true, true},
		{"unavailable after a transient error", []error{errors.New("timeout"), unavailable}, 2, true, true},
		{"transient errors are retried", []error{errors.New("timeout"), errors.New("timeout"), nil}, 3, false, false},
		{"persistent errors exhaust the attempts", []error{errors.New("no video url")}, 3, true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ext := &countingExtractor{errs: tc.errs}
			ps, perr := parser.New(nil, nil)
			if perr != nil {
				t.Fatal(perr)
			}
			h := &handler{parserService: ps}

			_, stats, err := h.fetchMedia(t.Context(), parser.GetLinkInfoResponse{Extractor: ext, MediaSource: "fake"}, 3, 0)

			if ext.calls != tc.wantCalls || stats.Attempts != tc.wantCalls {
				t.Errorf("calls = %d, attempts = %d; want %d", ext.calls, stats.Attempts, tc.wantCalls)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got := errors.Is(err, models.ErrMediaUnavailable); got != tc.wantUnavailable {
				t.Errorf("err = %v; unavailable = %v, want %v", err, got, tc.wantUnavailable)
			}
		})
	}
}
