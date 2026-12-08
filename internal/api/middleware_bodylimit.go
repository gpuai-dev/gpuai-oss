package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gpuai-dev/gpuai-oss/internal/api/public"
)

// DefaultMaxRequestBody is the largest request body any route accepts unless
// routeBodyLimits says otherwise: 1 MiB. The largest legitimate body on this
// server is an instance create with environment variables and a command,
// which is a few kilobytes.
const DefaultMaxRequestBody int64 = 1 << 20

// routeBodyLimits lists the routes that need more room than
// DefaultMaxRequestBody, keyed by "METHOD path-prefix". It is empty: no route
// in this server takes an upload or a large document. Add an entry here, with
// the reason, when one does.
var routeBodyLimits = map[string]int64{}

// maxBodyFor returns the body limit for a request.
func maxBodyFor(r *http.Request) int64 {
	for key, limit := range routeBodyLimits {
		method, prefix, _ := strings.Cut(key, " ")
		if r.Method == method && strings.HasPrefix(r.URL.Path, prefix) {
			return limit
		}
	}
	return DefaultMaxRequestBody
}

// BodyLimitMiddleware bounds the size of every request body before any
// handler, auth check, or body-hashing middleware reads it.
//
// A request that declares a body over the limit is refused with 413 without
// reading it. Any other body is read here, through http.MaxBytesReader, and
// handed on as an in-memory reader, so a body that turns out to be over the
// limit (a chunked upload has no declared length) also gets a 413 and never a
// half-read request. Reading up front costs at most the limit in memory per
// request in flight, and means no handler can forget the check.
func BodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		limit := maxBodyFor(r)
		if r.ContentLength > limit {
			writeBodyTooLarge(w, r, limit)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeBodyTooLarge(w, r, limit)
				return
			}
			writeBodyUnreadable(w, r)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// writeBodyTooLarge answers 413 in the error shape of the tree the request
// was for.
func writeBodyTooLarge(w http.ResponseWriter, r *http.Request, limit int64) {
	detail := fmt.Sprintf("Request body is too large. The limit is %d bytes.", limit)
	// The connection may still hold unread body bytes; do not reuse it.
	w.Header().Set("Connection", "close")
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		public.RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			public.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request_too_large", detail)
		})).ServeHTTP(w, r)
		return
	}
	writeProblem(w, http.StatusRequestEntityTooLarge, "request-too-large", detail)
}

// writeBodyUnreadable answers 400 when the body could not be read at all
// (the client went away or sent a broken chunked stream).
func writeBodyUnreadable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		public.RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			public.WriteProblem(w, r, http.StatusBadRequest, "validation_failed", "Failed to read request body")
		})).ServeHTTP(w, r)
		return
	}
	writeProblem(w, http.StatusBadRequest, "invalid-request", "Failed to read request body")
}
