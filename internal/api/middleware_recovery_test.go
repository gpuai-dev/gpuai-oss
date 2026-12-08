package api

// Asserts that a panic inside a handler wrapped by RecoveryMiddleware yields a
// clean HTTP 500 and never crashes the process.

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSentryRecovery_Returns500 wraps a panicking handler with
// RecoveryMiddleware and asserts rec.Code == 500. A middleware that does NOT
// recover lets the panic escape ServeHTTP. We trap that escape with a
// deferred recover so the test suite survives, and record it as a failure.
func TestSentryRecovery_Returns500(t *testing.T) {
	// Sanity: a non-panicking handler passes through untouched.
	t.Run("passthrough_ok", func(t *testing.T) {
		h := RecoveryMiddleware(okHandler())
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("passthrough: expected 200, got %d", rec.Code)
		}
	})

	t.Run("panic_returns_500", func(t *testing.T) {
		panicHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("boom")
		})
		h := RecoveryMiddleware(panicHandler)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
		rec := httptest.NewRecorder()

		// Trap an escaped panic so a middleware without a recover fails this test
		// instead of crashing the whole suite. RecoveryMiddleware recovers
		// internally, so this deferred recover never fires when it works.
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic escaped RecoveryMiddleware (no recovery): %v", r)
				}
			}()
			h.ServeHTTP(rec, req)
		}()

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected 500 on panic, got %d", rec.Code)
		}
	})
}
