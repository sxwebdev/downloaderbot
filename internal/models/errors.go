package models

import "errors"

// ErrMediaUnavailable marks a link whose media the source will not hand out:
// deleted, region-locked, age-restricted, an ad without a playable file. The
// answer does not change on retry, so callers report it at once instead of
// repeating the request.
var ErrMediaUnavailable = errors.New("media is unavailable")
