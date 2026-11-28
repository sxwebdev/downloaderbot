package instagram

import (
	"errors"
	"testing"
)

func TestExtractShortcodeFromLink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		link    string
		want    string
		wantErr error
	}{
		{"post", "https://www.instagram.com/p/CzBjgFiISfF/?igshid=x", "CzBjgFiISfF", nil},
		{"reel", "https://www.instagram.com/reel/C0tV4iMvlS_/", "C0tV4iMvlS_", nil},
		{"reels", "https://www.instagram.com/reels/Dfss4zdtdtg/", "Dfss4zdtdtg", nil},
		{"tv", "https://www.instagram.com/tv/AbCdEf_-123/", "AbCdEf_-123", nil},
		{"reels-videos", "https://www.instagram.com/reels/videos/XyZ12-_AbC/", "XyZ12-_AbC", nil},
		{"no-trailing-slash", "https://instagram.com/p/abcDEF", "abcDEF", nil},
		{"behind-username", "https://www.instagram.com/bluehuecat/p/DgNGgooNNEh/", "DgNGgooNNEh", nil},
		{"bare-path", "/p/DgNGgooNNEh/", "DgNGgooNNEh", nil},
		{"share", "https://www.instagram.com/share/BAPk412ws8", "", ErrShareLink},
		{"share-reel", "https://www.instagram.com/share/reel/BAPk412ws8", "", ErrShareLink},
		{"reels-audio", "https://www.instagram.com/reels/audio/28818007644529869?gwpx=x", "", errNoShortcode},
		{"username-ending-in-p", "https://www.instagram.com/shop/abcDEF/", "", errNoShortcode},
		{"code-only-in-query", "https://www.instagram.com/accounts/login/?next=/p/abcDEF/", "", errNoShortcode},
		{"type-without-code", "https://www.instagram.com/reel/", "", errNoShortcode},
		{"stories", "https://www.instagram.com/stories/someone/4034102960208081396", "", errNoShortcode},
		{"no-match", "https://example.com/page", "", errNoShortcode},
		{"empty", "", "", errNoShortcode},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ExtractShortcodeFromLink(tc.link)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
