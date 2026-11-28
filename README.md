# Downloader bot

This bot downloads media files from Instagram and YouTube and uploads them to the telegram bot

## Environment variables

Environment variables are [available here](ENVS.md)

### Required environment variables

```bash
DOWNLOADERBOT_TELEGRAM_BOT_API_TOKEN= # your telegram bot api token
```

### Providers

Every provider is **disabled by default**. List the ones to serve (names as the extractors
register them: `instagram`, `tiktok`, `twitter`, `youtube`, `pornhub`, `facebook`, ...):

```bash
DOWNLOADERBOT_ENABLED_PROVIDERS=instagram,tiktok,twitter
```

or in `config.yaml`:

```yaml
enabled_providers:
  - instagram
  - tiktok
  - twitter
```

A link of a supported but disabled provider is answered with "provider <name> is disabled", a
link no extractor handles with "this link is not supported". An unknown name stops the start.

## Known limitations

- **Inline results are capped at 20MB, not 50MB.** An inline result can only
  reference a URL, and Telegram downloads it itself — which the Bot API limits to
  "5 MB max size for photos and 20 MB max for other types of content". That is
  much stricter than the 50MB a bot may upload directly, so a video between 20MB
  and 50MB is delivered normally in a direct message but cannot be sent inline;
  the bot offers a download link for it instead. Instagram reels run past 20MB
  routinely — a two-minute 1080x1920 reel is around 22MB.
- **TikTok videos are not available in inline mode.** TikTok CDN URLs only serve the
  video when the request carries the visit cookies + a `tiktok.com` referer,
  so the bot has to download the bytes itself (which it does in direct messages).
  Telegram inline results, however, can only reference a publicly fetchable URL
  or an already-uploaded `file_id` — raw bytes cannot be attached. Making TikTok
  work inline therefore requires either pre-uploading the video to obtain a
  `file_id` (needs a storage chat) or proxying it through a public URL; this is
  planned but not implemented yet. TikTok works normally when the link is sent to
  the bot in a direct message. Photo posts are served without cookies, so they do
  work inline.
- **Some TikTok posts cannot be downloaded at all**: region-locked for the
  server's country, age-restricted (TikTok shows them only to signed-in users),
  ads without a playable file, deleted. The bot answers these at once with the
  reason instead of retrying.
- **The gRPC API is off by default.** Enable it with `DOWNLOADERBOT_GRPC_ENABLED=true`
  (or `grpc.enabled: true`).
- **The gRPC API returns media URLs, not bytes.** For TikTok the returned URL
  needs the same cookies/referer headers to download, which the API does not
  currently expose, so API clients cannot fetch TikTok videos directly yet.
