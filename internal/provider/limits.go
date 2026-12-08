package provider

import (
	"errors"
	"fmt"
	"io"
)

// MaxResponseBytes is the most a supplier adapter reads from one API
// response. A supplier's catalog is the largest legitimate response and is
// far below this; the limit exists so a supplier that misbehaves, or an
// address that is not the supplier at all, cannot make the server hold an
// arbitrary amount of data.
const MaxResponseBytes = 8 << 20

// ErrResponseTooLarge is returned when a response body is over the limit.
var ErrResponseTooLarge = errors.New("response body is over the size limit")

// ReadResponseBody reads a response body up to limit bytes. A longer body is
// an error, never a silently truncated read: a cut-off JSON document must not
// be mistaken for a short one.
func ReadResponseBody(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w (%d bytes)", ErrResponseTooLarge, limit)
	}
	return b, nil
}
