package instagram

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/pkg/browser"
)

// fakeLoader stands in for the headless browser.
type fakeLoader struct {
	res   *browser.Result
	err   error
	calls int
	url   string
}

func (f *fakeLoader) Load(_ context.Context, url string, _ ...browser.LoadOption) (*browser.Result, error) {
	f.calls++
	f.url = url
	return f.res, f.err
}

// newTestShareResolver serves the share link from h and returns the resolver
// and the share link to resolve.
func newTestShareResolver(t *testing.T, h http.HandlerFunc, loader *fakeLoader) (*ShareResolver, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	r := NewShareResolver()
	r.browser = loader
	return r, srv.URL + "/share/BAPk412ws8"
}

// errorPage is what Instagram serves a client it does not redirect: the share
// link's own page with no post on it.
const errorPage = `<html><head><title>Instagram</title></head>` +
	`<body><script>{"canonicalRouteName":"comet.igweb.PolarisErrorRoute"}</script></body></html>`

func TestShareResolver(t *testing.T) {
	t.Parallel()

	t.Run("reads the post from the redirect", func(t *testing.T) {
		t.Parallel()
		var gotPath, gotMode string
		loader := &fakeLoader{err: errors.New("browser must not be used")}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, req *http.Request) {
			gotPath, gotMode = req.URL.Path, req.Header.Get("Sec-Fetch-Mode")
			http.Redirect(w, req, "/p/DgNGgooNNEh/?knvt=x", http.StatusFound)
		}, loader)

		code, err := r.Resolve(t.Context(), link)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if code != "DgNGgooNNEh" {
			t.Errorf("code = %q, want DgNGgooNNEh", code)
		}
		if gotPath != "/share/BAPk412ws8" || gotMode != "navigate" {
			t.Errorf("request path = %q, Sec-Fetch-Mode = %q; want the share link as a browser navigation", gotPath, gotMode)
		}
		if loader.calls != 0 {
			t.Errorf("browser loads = %d, want 0", loader.calls)
		}
	})

	t.Run("reads the post from the canonical URL of a served post page", func(t *testing.T) {
		t.Parallel()
		loader := &fakeLoader{err: errors.New("browser must not be used")}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`<html><head><link href="https://www.instagram.com/reel/DgNGgooNNEh/" rel="canonical"></head></html>`))
		}, loader)

		code, err := r.Resolve(t.Context(), link)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if code != "DgNGgooNNEh" {
			t.Errorf("code = %q, want DgNGgooNNEh", code)
		}
	})

	t.Run("falls back to the browser's final URL", func(t *testing.T) {
		t.Parallel()
		loader := &fakeLoader{res: &browser.Result{
			FinalURL: "https://www.instagram.com/p/DgNGgooNNEh/?knvt=x",
			HTML:     "<html></html>",
		}}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(errorPage))
		}, loader)

		code, err := r.Resolve(t.Context(), link)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if code != "DgNGgooNNEh" {
			t.Errorf("code = %q, want DgNGgooNNEh", code)
		}
		if loader.url != link {
			t.Errorf("browser loaded %q, want the share link %q", loader.url, link)
		}
	})

	t.Run("falls back to og:url in the browser page", func(t *testing.T) {
		t.Parallel()
		loader := &fakeLoader{res: &browser.Result{
			FinalURL: "https://www.instagram.com/share/BAPk412ws8",
			HTML:     `<meta content="https://www.instagram.com/bluehuecat/p/DgNGgooNNEh/" property="og:url">`,
		}}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}, loader)

		code, err := r.Resolve(t.Context(), link)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if code != "DgNGgooNNEh" {
			t.Errorf("code = %q, want DgNGgooNNEh", code)
		}
	})

	t.Run("a redirect to the login page is not a post", func(t *testing.T) {
		t.Parallel()
		loader := &fakeLoader{res: &browser.Result{
			FinalURL: "https://www.instagram.com/accounts/login/?next=%2Fp%2FDgNGgooNNEh%2F",
			HTML:     errorPage,
		}}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, req *http.Request) {
			http.Redirect(w, req, "/accounts/login/?next=/p/DgNGgooNNEh/", http.StatusFound)
		}, loader)

		_, err := r.Resolve(t.Context(), link)
		if err == nil {
			t.Fatal("Resolve succeeded, want an error")
		}
		for _, part := range []string{"/accounts/login/", "not on a post", "not to a post"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not mention %q", err, part)
			}
		}
	})

	t.Run("reports both attempts when the browser fails too", func(t *testing.T) {
		t.Parallel()
		browserErr := errors.New("navigate: boom")
		loader := &fakeLoader{err: browserErr}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(errorPage))
		}, loader)

		_, err := r.Resolve(t.Context(), link)
		if !errors.Is(err, browserErr) {
			t.Fatalf("err = %v, want it to wrap the browser error", err)
		}
		if !strings.Contains(err.Error(), "share page names no post") {
			t.Errorf("error %q does not carry the http attempt", err)
		}
	})

	t.Run("does not start the browser once the context is done", func(t *testing.T) {
		t.Parallel()
		loader := &fakeLoader{err: errors.New("browser must not be used")}
		r, link := newTestShareResolver(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(errorPage))
		}, loader)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := r.Resolve(ctx, link); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if loader.calls != 0 {
			t.Errorf("browser loads = %d, want 0", loader.calls)
		}
	})
}

func TestShortcodeFromPage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		html   string
		want   string
		wantOK bool
	}{
		{"canonical", `<link rel="canonical" href="https://www.instagram.com/p/AAA111/">`, "AAA111", true},
		{"canonical-attrs-reversed", `<link href="https://www.instagram.com/p/AAA111/" rel="canonical" />`, "AAA111", true},
		{"og-url", `<meta property="og:url" content="https://www.instagram.com/user/reel/BBB222/">`, "BBB222", true},
		{"canonical-not-a-post-then-og-url", `<link rel="canonical" href="https://www.instagram.com/"><meta property="og:url" content="https://www.instagram.com/p/CCC333/">`, "CCC333", true},
		{"canonical-share", `<link rel="canonical" href="https://www.instagram.com/share/BAPk412ws8">`, "", false},
		{"error-page", errorPage, "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := shortcodeFromPage(tc.html)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("shortcodeFromPage = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
