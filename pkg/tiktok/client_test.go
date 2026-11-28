package tiktok

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
	"github.com/sxwebdev/downloaderbot/pkg/browser"
)

// fakeFetcher serves pages by URL and records the URLs it was asked for.
type fakeFetcher struct {
	pages map[string]*page
	err   error
	got   []string
}

func (f *fakeFetcher) fetch(_ context.Context, link string) (*page, error) {
	f.got = append(f.got, link)
	if f.err != nil {
		return nil, f.err
	}
	pg, ok := f.pages[link]
	if !ok {
		return nil, errors.New("unexpected fetch of " + link)
	}
	return pg, nil
}

const (
	shortLink = "https://vt.tiktok.com/ZSsDrJJUf/"
	photoURL  = "https://www.tiktok.com/@user/photo/7707212852284771602?_r=1"
	photoTwin = "https://www.tiktok.com/@user/video/7707212852284771602"
)

func TestClientGetMedia(t *testing.T) {
	t.Parallel()

	videoPage := func(t *testing.T) *page {
		return &page{
			finalURL: "https://www.tiktok.com/@user/video/1",
			html:     postPage(t, detail(0, "", videoItem("https://v16.tiktok.example/play.mp4", ""))),
			cookies:  "tt_chain_token=abc",
		}
	}
	photoPage := func(t *testing.T) *page {
		item := videoItem("", "")
		item["imagePost"] = map[string]any{"images": []any{map[string]any{
			"imageURL": map[string]any{"urlList": []string{"https://p16.example/1.jpeg"}},
		}}}
		return &page{finalURL: photoTwin, html: postPage(t, detail(0, "", item))}
	}

	t.Run("http page is enough", func(t *testing.T) {
		t.Parallel()
		httpF := &fakeFetcher{pages: map[string]*page{shortLink: videoPage(t)}}
		browserF := &fakeFetcher{err: errors.New("browser must not be used")}
		c := &Client{http: httpF, browser: browserF}

		media, err := c.GetMedia(t.Context(), shortLink)
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if media.Items[0].DownloadHeaders["Cookie"] != "tt_chain_token=abc" {
			t.Errorf("headers = %v, want the http visit cookies", media.Items[0].DownloadHeaders)
		}
		if len(browserF.got) != 0 {
			t.Errorf("browser fetched %q", browserF.got)
		}
	})

	t.Run("photo post is read from its video twin", func(t *testing.T) {
		t.Parallel()
		httpF := &fakeFetcher{pages: map[string]*page{
			shortLink: {finalURL: photoURL, html: postPage(t, nil)},
			photoTwin: photoPage(t),
		}}
		c := &Client{http: httpF, browser: &fakeFetcher{err: errors.New("browser must not be used")}}

		media, err := c.GetMedia(t.Context(), shortLink)
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if media.Type != string(models.MediaTypePhoto) || media.Items[0].Url != "https://p16.example/1.jpeg" {
			t.Errorf("media = %+v, want the photo", media)
		}
		if len(httpF.got) != 2 || httpF.got[1] != photoTwin {
			t.Errorf("http fetched %q, want the short link then %q", httpF.got, photoTwin)
		}
	})

	t.Run("unavailable answer skips the browser", func(t *testing.T) {
		t.Parallel()
		httpF := &fakeFetcher{pages: map[string]*page{
			shortLink: {html: postPage(t, detail(10231, "cross_border_violation", nil))},
		}}
		browserF := &fakeFetcher{err: errors.New("browser must not be used")}
		c := &Client{http: httpF, browser: browserF}

		_, err := c.GetMedia(t.Context(), shortLink)
		if !errors.Is(err, models.ErrMediaUnavailable) {
			t.Fatalf("err = %v, want ErrMediaUnavailable", err)
		}
		if len(browserF.got) != 0 {
			t.Errorf("browser fetched %q", browserF.got)
		}
	})

	t.Run("challenge page falls back to the browser", func(t *testing.T) {
		t.Parallel()
		httpF := &fakeFetcher{pages: map[string]*page{shortLink: {html: "<html>verify</html>"}}}
		browserF := &fakeFetcher{pages: map[string]*page{shortLink: videoPage(t)}}
		c := &Client{http: httpF, browser: browserF}

		media, err := c.GetMedia(t.Context(), shortLink)
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if media.Items[0].Url != "https://v16.tiktok.example/play.mp4" || len(browserF.got) != 1 {
			t.Errorf("media = %+v, browser fetched %q", media.Items[0], browserF.got)
		}
	})

	t.Run("browser photo post is read from its video twin", func(t *testing.T) {
		t.Parallel()
		httpF := &fakeFetcher{err: errors.New("tiktok returned 403 Forbidden")}
		browserF := &fakeFetcher{pages: map[string]*page{
			shortLink: {finalURL: photoURL, html: postPage(t, nil)},
			photoTwin: photoPage(t),
		}}
		c := &Client{http: httpF, browser: browserF}

		media, err := c.GetMedia(t.Context(), shortLink)
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if media.Type != string(models.MediaTypePhoto) {
			t.Errorf("media = %+v, want the photo", media)
		}
	})

	t.Run("both failing report both", func(t *testing.T) {
		t.Parallel()
		browserErr := errors.New("navigate: boom")
		c := &Client{
			http:    &fakeFetcher{err: errors.New("tiktok returned 403 Forbidden")},
			browser: &fakeFetcher{err: browserErr},
		}
		_, err := c.GetMedia(t.Context(), shortLink)
		if !errors.Is(err, browserErr) || !strings.Contains(err.Error(), "403") {
			t.Fatalf("err = %v, want the browser error with the http attempt", err)
		}
	})

	t.Run("done context does not start the browser", func(t *testing.T) {
		t.Parallel()
		browserF := &fakeFetcher{err: errors.New("browser must not be used")}
		c := &Client{http: &fakeFetcher{err: context.Canceled}, browser: browserF}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.GetMedia(ctx, shortLink); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(browserF.got) != 0 {
			t.Errorf("browser fetched %q", browserF.got)
		}
	})
}

func TestHTTPFetcher(t *testing.T) {
	t.Parallel()

	t.Run("follows the short link and keeps the visit cookies", func(t *testing.T) {
		t.Parallel()
		var gotUA, gotAccept string
		mux := http.NewServeMux()
		mux.HandleFunc("/ZSsDrJJUf/", func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "tt_chain_token", Value: "abc", Path: "/", HttpOnly: true})
			http.Redirect(w, r, "/@user/video/1?_r=1", http.StatusMovedPermanently)
		})
		mux.HandleFunc("/@user/video/1", func(w http.ResponseWriter, r *http.Request) {
			gotUA, gotAccept = r.Header.Get("User-Agent"), r.Header.Get("Accept")
			http.SetCookie(w, &http.Cookie{Name: "msToken", Value: "xyz", Path: "/"})
			_, _ = w.Write([]byte("<html>post</html>"))
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		f := &httpFetcher{transport: util.DefaultTransport()}
		pg, err := f.fetch(t.Context(), srv.URL+"/ZSsDrJJUf/")
		if err != nil {
			t.Fatalf("fetch: %v", err)
		}
		if pg.finalURL != srv.URL+"/@user/video/1?_r=1" {
			t.Errorf("finalURL = %q, want the redirect target", pg.finalURL)
		}
		if pg.html != "<html>post</html>" {
			t.Errorf("html = %q", pg.html)
		}
		for _, c := range []string{"tt_chain_token=abc", "msToken=xyz"} {
			if !strings.Contains(pg.cookies, c) {
				t.Errorf("cookies = %q, want %q", pg.cookies, c)
			}
		}
		if gotUA != browser.UserAgent || !strings.HasPrefix(gotAccept, "text/html") {
			t.Errorf("UA = %q, Accept = %q; want a browser navigation", gotUA, gotAccept)
		}
	})

	t.Run("each fetch starts with an empty jar", func(t *testing.T) {
		t.Parallel()
		var cookieSeen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookieSeen = append(cookieSeen, r.Header.Get("Cookie"))
			http.SetCookie(w, &http.Cookie{Name: "visit", Value: "1", Path: "/"})
			_, _ = w.Write([]byte("ok"))
		}))
		t.Cleanup(srv.Close)

		f := &httpFetcher{transport: util.DefaultTransport()}
		for range 2 {
			if _, err := f.fetch(t.Context(), srv.URL); err != nil {
				t.Fatalf("fetch: %v", err)
			}
		}
		if cookieSeen[1] != "" {
			t.Errorf("second visit sent %q, want no cookies from the first", cookieSeen[1])
		}
	})

	t.Run("non-200 is an error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		t.Cleanup(srv.Close)

		f := &httpFetcher{transport: util.DefaultTransport()}
		if _, err := f.fetch(t.Context(), srv.URL); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("err = %v, want the 403", err)
		}
	})
}

// fakeLoader stands in for browser.Manager.
type fakeLoader struct {
	res  *browser.Result
	opts int
}

func (f *fakeLoader) Load(_ context.Context, _ string, opts ...browser.LoadOption) (*browser.Result, error) {
	f.opts = len(opts)
	return f.res, nil
}

func TestBrowserFetcher(t *testing.T) {
	t.Parallel()
	loader := &fakeLoader{res: &browser.Result{FinalURL: photoURL, HTML: "<html></html>"}}
	f := &browserFetcher{mgr: loader}

	pg, err := f.fetch(t.Context(), shortLink)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if pg.finalURL != photoURL || pg.html != "<html></html>" {
		t.Errorf("page = %+v", pg)
	}
	if loader.opts != 1 {
		t.Errorf("Load got %d options, want the ready predicate", loader.opts)
	}
}
