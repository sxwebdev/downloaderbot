# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A Telegram bot (`gopkg.in/telebot.v3`, long polling) that takes a media link, extracts the
downloadable media, and sends it back — plus a gRPC API exposing the same extraction. TikTok is
scraped through a headless Chromium; Instagram is fetched with one browser-like HTTP request and
falls back to Chromium only when that fails; YouTube and ~40 other sites go through libraries.

## Commands

```bash
make start            # go run ./cmd/app start
make build            # -> ./.build/app
make test             # go test -race -count=1 ./...
make test-cover       # coverage + open HTML report
make fmt              # go fix ./... && gofumpt -l -w .
make vuln             # govulncheck
make genproto         # regenerate pb/ from proto/bot.proto
make genenvs          # regenerate config.template.yaml + ENVS.md from the Config struct
make grpcui           # grpcui against localhost:9000
make docker-run       # build local image and run it (needs .env with TELEGRAM_BOT_API_TOKEN)
make release-preview  # goreleaser dry run into ./dist
```

Running one test / package:

```bash
go test -race -run TestTruncateRunes ./internal/services/telegram/
go test -race -short ./...     # skips the live-network tests (see below)
```

`pkg/instagram` and `pkg/tiktok` contain **integration tests that hit the real sites and launch a
browser** (`instagram_test.go`, `browser_test.go`, `tiktok_test.go`). They are gated by
`testing.Short()`, so use `-short` when offline or when a failure would only mean "Instagram
changed its markup again". Everything else is pure unit tests.

Two indirect dependencies are held back on purpose, because their newer majors break modules that are
already at their latest release: `github.com/ysmood/fetchup` stays at v0.2.x (go-rod v0.116.2's
launcher calls the old `fetchup.New` signature) and `github.com/gobwas/glob` at v0.2.x (`gocolly/colly`
v2.3.0 uses `glob.Glob`, removed in glob v1). A blanket `go get -u ./...` bumps both and the build
fails in `go-rod/rod/lib/launcher` and `gocolly/colly/v2`; downgrade them again with
`go get github.com/ysmood/fetchup@v0.2.3 github.com/gobwas/glob@v0.2.3`.

`make genenvs` must be re-run after any change to `internal/config.Config` — `ENVS.md` and
`config.template.yaml` are generated artifacts, never edit them by hand.

Commits follow Conventional Commits with a scope, e.g. `fix(instagram): anchor caption to the
requested post`.

## Configuration

`internal/config.Load` (via `sxwebdev/xconfig`) merges, in order: `config.yaml`, `.env`, then
`DOWNLOADERBOT_*` environment variables. Unknown fields are rejected
(`WithDisallowUnknownFields`) and the struct is validated. Only
`DOWNLOADERBOT_TELEGRAM_BOT_API_TOKEN` is required. `enabled_providers`
(`DOWNLOADERBOT_ENABLED_PROVIDERS`, comma-separated) lists the extractor names the bot serves and is
**empty by default — every provider off**; `parser.New` rejects an unknown name at start, and
`GetLinkInfo` answers a registered-but-disabled source with `*parser.ProviderDisabledError` and an
unknown host with `parser.ErrUnsupportedLink` (plain replies in chat/inline, `FailedPrecondition` /
`InvalidArgument` over gRPC). xconfig also parses command-line flags, so a test calling
`config.Load` must hide `go test`'s own from `os.Args`. The gRPC API is **off by default**
(`grpc.enabled` / `DOWNLOADERBOT_GRPC_ENABLED`): `config.GrpcConfig` mirrors mx's
`grpc_transport.Config` with `Enabled` defaulting to false, because mx's `default:"true"` tag
can't be overridden from `SetDefaults` (xconfig applies tag defaults afterwards to every zero
value, and false is zero). `BROWSER_BIN` (read directly by
`pkg/browser`, not through the config struct) points go-rod at a system Chromium — required in
the Alpine image, which sets it to `/usr/bin/chromium-browser`.

## Architecture

Startup (`cmd/app/start.go`) builds a `tkcrm/mx` launcher and registers three services: pingpong,
the gRPC transport, and the Telegram service. The parser service is a plain dependency of both
entry points, not a runnable service.

```
Telegram handler ─┐
                  ├─> parser.Service ─> extractor.Registry ─> Extractor ─> models.Media
gRPC BotService  ─┘                                                             │
                                                            internal/media.Loader (download)
```

### Extractor registry (`pkg/extractor`)

Every source implements `Extractor{ Name(); Hosts(); Extract(ctx, url) }`. `init.go` registers
them into the process-wide `DefaultRegistry` at package init; the registry indexes by host and
resolves a link with `GetByURL`. **Hosts are normalized** — `www.`, `m.` and `mobile.` prefixes
are stripped — and a host that is not registered resolves to its closest registered parent domain
(`rt.pornhub.com` → `pornhub.com`), so extractors list only the canonical host (`instagram.com`),
but _must_ list short links on other domains explicitly (`b23.tv`, `redd.it`, ...).

Six registration groups:

- `instagram` — custom: `FallbackFetcher(HTTPFetcher, BrowserFetcher)`. The media JSON is in the
  server-rendered document, which Instagram serves to plain HTTP when the request carries a full
  browser navigation `Accept` (a bare `text/html` gets a page without media). This is ~6x faster
  than rendering in the CPU-limited pod; `instagram_fetches_total{method}` shows how often the
  browser fallback is still needed. App share links (`/share/<id>`) carry no shortcode:
  `ExtractShortcodeFromLink` returns `ErrShareLink` and `ShareResolver` reads the post from the
  redirect Instagram answers with (browser fallback again).
- `youtube` — `kkdai/youtube`; returns one item per quality/format rather than a single file.
- `tiktok` — custom: the post page over plain HTTP (a fresh cookie jar per fetch; its cookies are
  the visit cookies the video CDN demands), headless browser as the fallback;
  `tiktok_fetches_total{method}` shows how often the browser is still needed. The post is read
  from the `__UNIVERSAL_DATA_FOR_REHYDRATION__` JSON (`webapp.video-detail`). Photo posts render
  no post data on `/@user/photo/<id>`, so the same id is fetched under `/video/<id>`. A non-zero
  `statusCode` (region lock, deleted), an age-restricted or ad item without a file is
  `models.ErrMediaUnavailable`: no browser fallback, and `fetchMedia` does not retry it.
  **Deliberately not mapped in the lux host table** — lux's TikTok extractor is blocked by anti-bot.
- `twitter` — custom (`pkg/twitter`): X's syndication endpoint (`cdn.syndication.twimg.com/
  tweet-result`, the one embedded posts load from) returns whole MP4 variants, photos and the text
  in ~0.25s; the best bitrate estimated to fit 50MB is picked. lux's X scraper only found HLS
  segments, so X is **not mapped in the lux host table**. 404, a tombstone or an empty answer is
  `models.ErrMediaUnavailable`.
- `pornhub` — custom (`pkg/pornhub`): the watch page's `get_media` URL, asked with the page's
  cookies, lists one MP4 per quality; sizes come from a HEAD without a `Referer` (lux sent the
  file's own URL as `Referer`, which the CDN answers with 404 — every link failed). The files are
  signed for the server's IP, so the items carry `DownloadHeaders`: never offered as a link.
- `lux` — one `lux.Extractor` per site, built from the `hostToSite` map. Adding a lux-backed site
  = add the blank import, the `hostToSite` entry, and the `siteToSource` entry.

Registration panics on duplicate name or host, so a collision fails at startup, not at runtime.

### Headless browser (`pkg/browser`)

One lazily-launched, process-wide `Manager` (`browser.Default()`), pre-warmed in a goroutine at
startup and closed on shutdown. Each Chromium serves `maxLoadsPerBrowser` loads, then is retired
(process killed, profile dir deleted) and replaced in the background — a long-lived Chromium only
grows. Tabs are closed through a browser-scoped context, never the request one: a close bound to a
cancelled request context is silently not sent and the tab lives forever. `Load` opens a page, **blocks image/media/font/stylesheet
requests** (the extractors only need the server-rendered JSON) and snapshots the HTML.

The latency-critical part is `WithReady(pred)`: instead of waiting for the load event plus a
settle delay, `Load` polls the rendered HTML and returns the moment the predicate matches. Ready
predicates must match a _value-bearing_ pattern (reuse the extraction regex), not a bare key —
TikTok short links render an interstitial containing `"playAddr":""`, and Instagram pages mention
the keys before hydration. Both would otherwise yield an unparsable snapshot.

Extraction itself reads the embedded JSON (regexes in `pkg/instagram/browser.go`, a decoded
struct in `pkg/tiktok/page.go`), not DOM queries. `pkg/instagram/browser.go` has non-obvious invariants worth preserving: a post page also
embeds _other_ posts (suggested reels), so the caption is anchored to the requested shortcode
rather than taken from the first `"caption"` on the page; and dimension pairs are parsed
order-agnostically because reels emit `original_height` before `original_width` (getting this
wrong makes Telegram render portrait video as a square).

### Media download (`internal/media`)

`Loader` is the single place that knows source-specific download requirements. Its distinction
drives behavior across all three consumers:

- `DirectURL(item)` returns `("", false)` when the item carries `DownloadHeaders` (TikTok needs
  visit cookies + a `tiktok.com` referer). Such items **cannot** be offered as Telegram inline
  results or fetched by gRPC clients — see "Known limitations" in [README.md](README.md).
- `Open(ctx, item)` streams the body with those headers applied — the direct-message path.
- `ContentLength(ctx, item)` does a HEAD so the 50MB Telegram cap can be checked without
  downloading.

### Telegram handlers (`internal/services/telegram/handler.go`)

Three handlers, all wrapped in `handler.recover` so a panic doesn't kill the polling loop.
Chat (`OnText`) and inline (`OnQuery`) share `fetchMedia`, differing only in budget: chat gets a
5-minute context and 2s retry delay, inline gets 10s and 1s because Telegram times inline queries
out. YouTube takes a separate path (`processYoutube`) that posts a formatted list of
quality/download links instead of uploading bytes, and is rejected outright in inline mode.

Two recurring gotchas encoded here: media over `maxFileSize` (50MB) falls back to a download-link
message in both chat and inline; and captions are arbitrary user text sent **without**
`ModeMarkdown` — an unbalanced `*` or `[` makes Telegram reject the whole message with a 400.

Items that all carry a `Quality` are renditions of one video (lux, Pornhub): `pickRendition`
sends the largest within 50MB instead of an album of every quality. The too-large notice links the
file only when `DirectURL` allows it, else the post.

Chat delivery: the bot downloads the media and uploads it to Telegram (streamed for a single item,
buffered for albums). Sending by URL — Telegram fetching the CDN file itself — was tried for
Instagram in v0.5.13 and **rolled back**: ~1.5s p50 against ~0.7s for the upload, and ~17s lost
when Telegram failed a fetch (`WEBPAGE_CURL_FAILED`); see the note in `deliver.go`. Title +
caption ride on the (first) media message when they fit 1024 UTF-16 units, otherwise they follow
as a separate message. While a chat link is processed, `keepChatAction` keeps "sending video…" up.

Rate limiting is in-memory, 10 requests/minute per chat ID (`internal/limiter`, `ulule/limiter`).

## Notable decisions

Instagram Stories support was evaluated and **declined** — see
[docs/instagram-stories.md](docs/instagram-stories.md). Stories need an authenticated session that
inevitably hits human-only challenges, which conflicts with the project's "runs unattended"
requirement. Don't re-add it without re-reading that doc.
