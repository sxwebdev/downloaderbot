package extractor

import (
	"context"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
	extPornhub "github.com/sxwebdev/downloaderbot/pkg/extractor/pornhub"
	extTwitter "github.com/sxwebdev/downloaderbot/pkg/extractor/twitter"
)

type fakeExtractor struct {
	name  string
	hosts []string
}

func (f *fakeExtractor) Name() string                                           { return f.name }
func (f *fakeExtractor) Hosts() []string                                        { return f.hosts }
func (f *fakeExtractor) Extract(context.Context, string) (*models.Media, error) { return nil, nil }

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry()

	// `www.` prefix would normalize to the same host — registry rejects duplicates,
	// so only the canonical form is listed here.
	a := &fakeExtractor{name: "site-a", hosts: []string{"a.test"}}
	b := &fakeExtractor{name: "site-b", hosts: []string{"b.test"}}

	if err := r.Register(a); err != nil {
		t.Fatalf("register a: %v", err)
	}
	if err := r.Register(b); err != nil {
		t.Fatalf("register b: %v", err)
	}

	if _, ok := r.GetByName("site-a"); !ok {
		t.Fatal("expected site-a by name")
	}
	if _, ok := r.GetByName("missing"); ok {
		t.Fatal("did not expect missing")
	}

	ext, err := r.GetByURL("https://m.a.test/foo")
	if err != nil {
		t.Fatalf("GetByURL: %v", err)
	}
	if ext.Name() != "site-a" {
		t.Fatalf("got %q, want site-a", ext.Name())
	}
}

func TestRegistry_RegisterDuplicate(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(&fakeExtractor{name: "x", hosts: []string{"x.test"}}); err != nil {
		t.Fatalf("first register: %v", err)
	}
	err := r.Register(&fakeExtractor{name: "x", hosts: []string{"y.test"}})
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("want duplicate error, got %v", err)
	}

	err = r.Register(&fakeExtractor{name: "y", hosts: []string{"x.test"}})
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("want host duplicate error, got %v", err)
	}
}

func TestRegistry_GetByURL_Unsupported(t *testing.T) {
	r := NewRegistry()
	if _, err := r.GetByURL("https://nowhere.test"); err == nil {
		t.Fatal("expected error for unsupported host")
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"WWW.Example.com":    "example.com",
		"m.youtube.com":      "youtube.com",
		"mobile.twitter.com": "twitter.com",
		"example.com":        "example.com",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// X links go to the syndication-based extractor: lux's X scraper only found HLS
// segments, and the bot ended up uploading the post page as an empty video.
func TestDefaultRegistry_XLinksUseTheTwitterExtractor(t *testing.T) {
	t.Parallel()
	for _, link := range []string{
		"https://x.com/btc21000m/status/2126414007179575734/video/1?s=46",
		"https://twitter.com/user/status/1683920951807971329",
		"https://mobile.twitter.com/user/status/1683920951807971329",
		"https://www.x.com/user/status/1683920951807971329",
	} {
		ext, err := DefaultRegistry.GetByURL(link)
		if err != nil {
			t.Fatalf("GetByURL(%q): %v", link, err)
		}
		if _, ok := ext.(*extTwitter.Extractor); !ok {
			t.Errorf("GetByURL(%q) = %T (%s), want the twitter extractor", link, ext, ext.Name())
		}
	}
}

// Language and regional subdomains resolve to the closest registered parent
// domain; an explicitly registered subdomain keeps its own extractor.
func TestRegistry_ParentDomainLookup(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	site := &fakeExtractor{name: "site", hosts: []string{"site.test"}}
	short := &fakeExtractor{name: "short", hosts: []string{"vt.site.test"}}
	for _, e := range []Extractor{site, short} {
		if err := r.Register(e); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		host string
		want Extractor
	}{
		{"site.test", site},
		{"rt.site.test", site},
		{"www.de.site.test", site},
		{"a.b.site.test", site},
		{"vt.site.test", short},
		{"x.vt.site.test", short},
		{"othersite.test", nil},
		{"test", nil},
		{"", nil},
	}
	for _, tc := range tests {
		got, ok := r.GetByHost(tc.host)
		if tc.want == nil {
			if ok {
				t.Errorf("GetByHost(%q) = %s, want none", tc.host, got.Name())
			}
			continue
		}
		if !ok || got != tc.want {
			t.Errorf("GetByHost(%q) = %v, want %s", tc.host, got, tc.want.Name())
		}
	}
}

func TestDefaultRegistry_PornhubLinksUseThePornhubExtractor(t *testing.T) {
	t.Parallel()
	for _, link := range []string{
		"https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373",
		"https://www.pornhub.com/view_video.php?viewkey=6acaf92c28373",
		"https://de.pornhub.com/view_video.php?viewkey=6acaf92c28373",
		"https://pornhub.org/view_video.php?viewkey=6af9e4bea42ae#1",
	} {
		ext, err := DefaultRegistry.GetByURL(link)
		if err != nil {
			t.Fatalf("GetByURL(%q): %v", link, err)
		}
		if _, ok := ext.(*extPornhub.Extractor); !ok {
			t.Errorf("GetByURL(%q) = %T, want the pornhub extractor", link, ext)
		}
	}
}
