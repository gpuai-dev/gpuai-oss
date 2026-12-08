package generic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// oversized streams a JSON string longer than the response limit.
func oversized(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	chunk := []byte(strings.Repeat("a", 64<<10))
	_, _ = w.Write([]byte(`{"offerings":[],"padding":"`))
	for sent := 0; sent <= provider.MaxResponseBytes+(1<<20); sent += len(chunk) {
		if _, err := w.Write(chunk); err != nil {
			return
		}
	}
	_, _ = w.Write([]byte(`"}`))
}

// A supplier response over the limit is an error, for a success status and
// for an error status alike, and is never decoded as a short document.
func TestClient_ResponseBodyIsCapped(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { oversized(w, status) }))
		var out availableResponse
		_, err := NewClient().do(context.Background(), http.MethodGet, srv.URL+"/v1/gpu/available", nil, &out, "")
		srv.Close()
		if !errors.Is(err, provider.ErrResponseTooLarge) {
			t.Errorf("status %d: err = %v, want ErrResponseTooLarge", status, err)
		}
	}
}

// An error response keeps only the start of its body in the error.
func TestClient_ErrorBodyIsTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"no_capacity","detail":"` + strings.Repeat("x", 1<<20) + `"}`))
	}))
	defer srv.Close()
	_, err := NewClient().do(context.Background(), http.MethodGet, srv.URL+"/v1/gpu/available", nil, nil, "")
	if err == nil {
		t.Fatal("want an error for HTTP 400")
	}
	if len(err.Error()) > maxErrorBodyBytes+200 {
		t.Errorf("the error carries %d bytes of the response body", len(err.Error()))
	}
	if !strings.Contains(err.Error(), "no_capacity") {
		t.Errorf("the error lost the supplier's error code: %.80s", err.Error())
	}
}
