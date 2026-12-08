package vultr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// A response over the limit is an error and is never decoded as a short
// document.
func TestClient_ResponseBodyIsCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := []byte(strings.Repeat("a", 64<<10))
		_, _ = w.Write([]byte(`{"padding":"`))
		for sent := 0; sent <= provider.MaxResponseBytes+(1<<20); sent += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer srv.Close()
	c := NewClient("test-key", WithBaseURL(srv.URL))
	var out map[string]any
	_, err := c.do(context.Background(), http.MethodGet, "/account", nil, &out)
	if !errors.Is(err, provider.ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}
}
