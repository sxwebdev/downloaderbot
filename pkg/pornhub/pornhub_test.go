package pornhub

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/internal/util"
)

func TestViewKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		link, want string
	}{
		{"https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373", "6acaf92c28373"},
		{"https://www.pornhub.com/view_video.php?viewkey=ph5f1c2&t=30", "ph5f1c2"},
		{"https://pornhub.org/view_video.php?viewkey=6af9e4bea42ae#1", "6af9e4bea42ae"},
		{"https://www.pornhub.com/embed/6acaf92c28373", "6acaf92c28373"},
		{"https://www.pornhub.com/view_video.php", ""},
		{"https://www.pornhub.com/view_video.php?viewkey=../../x", ""},
		{"https://www.pornhub.com/model/someone", ""},
	}
	for _, tc := range tests {
		got, err := ViewKey(tc.link)
		if tc.want == "" {
			if !errors.Is(err, ErrNoViewKey) {
				t.Errorf("ViewKey(%q) = %q, %v; want ErrNoViewKey", tc.link, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ViewKey(%q) = %q, %v; want %q", tc.link, got, err, tc.want)
		}
	}
}

// fakeSite serves a watch page, its get_media list (empty without the page's
// cookie, as the real one) and the files (HEAD only, rejecting a Referer that
// equals the file URL the way the real CDN does).
type fakeSite struct {
	srv       *httptest.Server
	page      string // page body; %s is replaced with the server URL
	pageCode  int
	sizes     map[string]int64
	mu        sync.Mutex
	gotPage   string
	listCalls int
}

func newFakeSite(t *testing.T, page string) *fakeSite {
	t.Helper()
	f := &fakeSite{page: page, pageCode: http.StatusOK, sizes: map[string]int64{
		"/v/240.mp4": 30 << 20, "/v/480.mp4": 45 << 20, "/v/720.mp4": 90 << 20,
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("/view_video.php", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.gotPage = r.URL.Query().Get("viewkey")
		f.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "ss", Value: "visit", Path: "/"})
		w.WriteHeader(f.pageCode)
		_, _ = fmt.Fprint(w, strings.ReplaceAll(f.page, "%s", strings.ReplaceAll(f.srv.URL, "/", `\/`)))
	})
	mux.HandleFunc("/video/get_media", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.listCalls++
		f.mu.Unlock()
		if c, err := r.Cookie("ss"); err != nil || c.Value != "visit" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		u := strings.ReplaceAll(f.srv.URL, "/", `\/`)
		_, _ = fmt.Fprintf(w, `[`+
			`{"format":"mp4","quality":"240","width":426,"height":240,"videoUrl":"%[1]s\/v\/240.mp4"},`+
			`{"format":"mp4","quality":480,"width":852,"height":480,"videoUrl":"%[1]s\/v\/480.mp4"},`+
			`{"format":"mp4","quality":"720","width":1280,"height":720,"videoUrl":"%[1]s\/v\/720.mp4"},`+
			`{"format":"hls","quality":"720","videoUrl":"%[1]s\/v\/master.m3u8"}]`, u)
	})
	mux.HandleFunc("/v/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == "http://"+r.Host+r.URL.RequestURI() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		size, ok := f.sizes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(size))
		w.WriteHeader(http.StatusOK)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) client() *Client {
	return &Client{transport: util.DefaultTransport(), baseURL: f.srv.URL + "/view_video.php?viewkey="}
}

const watchPage = `<html><script>var flashvars_492661215 = {"video_duration":"923",` +
	`"image_url":"https:\/\/ei.phncdn.example\/thumb.jpg","video_title":"A \"quoted\" title",` +
	`"mediaDefinitions":[{"format":"hls","videoUrl":"%s\/hls\/master.m3u8"},` +
	`{"format":"mp4","videoUrl":"%s\/video\/get_media?s=eyJrIjoi&v=6acaf92c28373"}]};</script></html>`

func TestGetMedia(t *testing.T) {
	t.Parallel()

	t.Run("renditions with sizes", func(t *testing.T) {
		t.Parallel()
		site := newFakeSite(t, watchPage)

		media, err := site.client().GetMedia(t.Context(), "https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373")
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if site.gotPage != "6acaf92c28373" {
			t.Errorf("page viewkey = %q, want the link's", site.gotPage)
		}
		if media.Source != models.MediaSourcePornhub || media.Title != `A "quoted" title` || media.Id != "6acaf92c28373" {
			t.Errorf("media = %+v", media)
		}
		if len(media.Items) != 3 {
			t.Fatalf("items = %d, want the three mp4 renditions", len(media.Items))
		}
		want := map[string]int64{"240": 30 << 20, "480": 45 << 20, "720": 90 << 20}
		for _, it := range media.Items {
			if it.ContentLength != want[it.Quality] {
				t.Errorf("%s: size = %d, want %d", it.Quality, it.ContentLength, want[it.Quality])
			}
			if it.Type != models.MediaTypeVideo || it.Duration != 923 || it.ThumbnailUrl != "https://ei.phncdn.example/thumb.jpg" {
				t.Errorf("%s: item = %+v", it.Quality, it)
			}
			// The files are signed for the server's IP: the headers mark them as
			// not shareable as a link.
			if len(it.DownloadHeaders) == 0 {
				t.Errorf("%s: no download headers", it.Quality)
			}
		}
	})

	t.Run("unknown size stays unknown", func(t *testing.T) {
		t.Parallel()
		site := newFakeSite(t, watchPage)
		delete(site.sizes, "/v/480.mp4")

		media, err := site.client().GetMedia(t.Context(), "https://www.pornhub.com/view_video.php?viewkey=6acaf92c28373")
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		for _, it := range media.Items {
			if it.Quality == "480" && it.ContentLength != 0 {
				t.Errorf("480 size = %d, want 0 when HEAD fails", it.ContentLength)
			}
		}
	})

	unavailable := []struct {
		name string
		page string
		code int
	}{
		{"removed", `<html><div class="removed">This video has been removed</div></html>`, http.StatusOK},
		{"geo-blocked", `<html><p>This video is unavailable in your country.</p></html>`, http.StatusOK},
		{"not found", `<html>Page Not Found</html>`, http.StatusNotFound},
	}
	for _, tc := range unavailable {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			site := newFakeSite(t, tc.page)
			site.pageCode = tc.code
			if _, err := site.client().GetMedia(t.Context(), "https://www.pornhub.com/view_video.php?viewkey=abc"); !errors.Is(err, models.ErrMediaUnavailable) {
				t.Fatalf("err = %v, want ErrMediaUnavailable", err)
			}
		})
	}

	t.Run("page without player is a plain error", func(t *testing.T) {
		t.Parallel()
		site := newFakeSite(t, `<html>please verify your age</html>`)
		_, err := site.client().GetMedia(t.Context(), "https://www.pornhub.com/view_video.php?viewkey=abc")
		if err == nil || errors.Is(err, models.ErrMediaUnavailable) {
			t.Fatalf("err = %v, want a retryable error", err)
		}
	})

	t.Run("server error is a plain error", func(t *testing.T) {
		t.Parallel()
		site := newFakeSite(t, watchPage)
		site.pageCode = http.StatusServiceUnavailable
		_, err := site.client().GetMedia(t.Context(), "https://www.pornhub.com/view_video.php?viewkey=abc")
		if err == nil || errors.Is(err, models.ErrMediaUnavailable) || !strings.Contains(err.Error(), "503") {
			t.Fatalf("err = %v, want a retryable 503", err)
		}
	})

	t.Run("link without viewkey", func(t *testing.T) {
		t.Parallel()
		site := newFakeSite(t, watchPage)
		if _, err := site.client().GetMedia(t.Context(), "https://www.pornhub.com/"); !errors.Is(err, ErrNoViewKey) {
			t.Fatalf("err = %v, want ErrNoViewKey", err)
		}
	})
}

// The site answers 403 to Go's HTTP/2 client and to a TLS hello that offers
// ALPN; the client must speak HTTP/1.1 and offer no ALPN, even to a server that
// supports h2.
func TestHTTP1Only(t *testing.T) {
	t.Parallel()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(r.Proto))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	// Trust the test certificate without replacing the TLS config: the config
	// New built is what is under test (a clone of the shared transport carried
	// its "h2" ALPN offer, and the server then spoke HTTP/2 to an HTTP/1.1
	// client: EOF on every request in production).
	tr := New().transport.(*http.Transport)
	if tr.TLSClientConfig != nil && len(tr.TLSClientConfig.NextProtos) != 0 {
		t.Errorf("ALPN offer = %v, want none", tr.TLSClientConfig.NextProtos)
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr.TLSClientConfig.RootCAs = pool

	resp, err := (&http.Client{Transport: tr}).Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 1 {
		t.Fatalf("status = %s over %s, want 200 over HTTP/1.1", resp.Status, resp.Proto)
	}
	if util.DefaultTransport().TLSNextProto != nil && len(util.DefaultTransport().TLSNextProto) == 0 {
		t.Error("the shared transport lost HTTP/2: http1Transport must work on a clone")
	}
}
