package instagram

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	errNoShortcode = errors.New("couldn't extract the media shortcode from the link")

	// ErrShareLink is returned for an instagram.com/share/<id> link: the id is
	// not the post's shortcode, so the link has to go through ShareResolver.
	ErrShareLink = errors.New("share link has no shortcode until it is resolved")

	reShortcode = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// ExtractShortcodeFromLink extracts the media shortcode from a post URL or path:
// /p/<code>, /reel/<code>, /reels/<code>, /reels/videos/<code>, /tv/<code>, also
// behind a username segment (/<user>/p/<code>/, as og:url spells it). Only the
// path is read, so a query such as ?next=/p/<code>/ does not count.
//
// The path is matched segment by segment rather than with a substring regex: a
// substring match takes "p/" from the end of any segment (/shop/<x> reads as
// shortcode <x>) and misses /reels/<code>, the path Instagram's reels tab
// shares. Share links (/share/<id>) are rejected, because the id is not the
// post's shortcode: they fail with ErrShareLink and go through ShareResolver.
func ExtractShortcodeFromLink(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil {
		return "", errNoShortcode
	}

	segs := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	for i, seg := range segs {
		switch seg {
		case "share":
			return "", ErrShareLink
		case "p", "tv", "reel", "reels":
		default:
			continue
		}

		rest := segs[i+1:]
		if seg == "reels" && len(rest) > 0 {
			switch rest[0] {
			case "videos":
				rest = rest[1:]
			case "audio":
				// /reels/audio/<id> is a sound's page, not a post.
				return "", errNoShortcode
			}
		}
		if len(rest) > 0 && reShortcode.MatchString(rest[0]) {
			return rest[0], nil
		}
		return "", errNoShortcode
	}
	return "", errNoShortcode
}
