package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/api/public"
)

// chunked hides the length of a body, the way a chunked upload does, so the
// limit cannot be enforced from Content-Length alone.
type chunked struct{ io.Reader }

// bodySeen records what the wrapped handler received.
type bodySeen struct {
	called bool
	body   []byte
}

func (b *bodySeen) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.called = true
		b.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})
}

func TestBodyLimit_DeclaredLengthOverLimitIsRefusedUnread(t *testing.T) {
	seen := &bodySeen{}
	read := 0
	body := readCounter{r: bytes.NewReader(make([]byte, DefaultMaxRequestBody+1)), n: &read}
	req := httptest.NewRequest(http.MethodPost, "/v1/ssh-keys", body)
	req.ContentLength = DefaultMaxRequestBody + 1
	rec := httptest.NewRecorder()
	BodyLimitMiddleware(seen.handler()).ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", rec.Code)
	}
	if seen.called {
		t.Error("the handler ran for an oversized request")
	}
	if read != 0 {
		t.Errorf("%d body bytes were read before the refusal, want 0", read)
	}
}

func TestBodyLimit_UndeclaredLengthOverLimitIsRefused(t *testing.T) {
	seen := &bodySeen{}
	read := 0
	// 64 MiB with no declared length: at most the limit plus one read may be
	// consumed before the refusal.
	body := readCounter{r: io.LimitReader(zeros{}, 64<<20), n: &read}
	req := httptest.NewRequest(http.MethodPost, "/v1/instances", chunked{body})
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	BodyLimitMiddleware(seen.handler()).ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", rec.Code)
	}
	if seen.called {
		t.Error("the handler ran for an oversized request")
	}
	if int64(read) > 2*DefaultMaxRequestBody {
		t.Errorf("%d body bytes were read, want no more than about the %d byte limit", read, DefaultMaxRequestBody)
	}
}

func TestBodyLimit_BodyAtLimitPassesWhole(t *testing.T) {
	for _, declared := range []bool{true, false} {
		seen := &bodySeen{}
		payload := bytes.Repeat([]byte("a"), int(DefaultMaxRequestBody))
		var body io.Reader = bytes.NewReader(payload)
		if !declared {
			body = chunked{body}
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/instances", body)
		if !declared {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		BodyLimitMiddleware(seen.handler()).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !seen.called {
			t.Fatalf("declared=%v: status %d, handler called %v; want the request passed on", declared, rec.Code, seen.called)
		}
		if !bytes.Equal(seen.body, payload) {
			t.Errorf("declared=%v: handler saw %d bytes, want the %d sent", declared, len(seen.body), len(payload))
		}
	}
}

func TestBodyLimit_NoBodyPassesUntouched(t *testing.T) {
	seen := &bodySeen{}
	req := httptest.NewRequest(http.MethodGet, "/v1/instances", nil)
	rec := httptest.NewRecorder()
	BodyLimitMiddleware(seen.handler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !seen.called {
		t.Fatalf("status %d, handler called %v", rec.Code, seen.called)
	}
}

// The 413 uses the error shape of the tree the request was for, and says
// what the limit is.
func TestBodyLimit_ErrorShape(t *testing.T) {
	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, chunked{io.LimitReader(zeros{}, 4<<20)})
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		BodyLimitMiddleware(okHandler()).ServeHTTP(rec, req)
		return rec
	}

	rec := post("/v1/ssh-keys")
	var p public.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode public problem: %v (%s)", err, rec.Body.String())
	}
	if rec.Code != 413 || p.Status != 413 || p.Code != "request_too_large" || p.RequestID == "" {
		t.Errorf("public 413 = status %d, body %+v", rec.Code, p)
	}
	if !strings.Contains(p.Detail, "1048576 bytes") {
		t.Errorf("detail %q does not name the limit", p.Detail)
	}
	if rec.Header().Get("X-Request-Id") != p.RequestID {
		t.Errorf("X-Request-Id header %q does not match body %q", rec.Header().Get("X-Request-Id"), p.RequestID)
	}
	if _, ok := public.CodeRegistry()["request_too_large"]; !ok {
		t.Error("request_too_large is not a registered error code")
	}

	rec = post("/internal/instances/gpu-abcd1234/ready")
	var ip ProblemDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &ip); err != nil {
		t.Fatalf("decode internal problem: %v (%s)", err, rec.Body.String())
	}
	if rec.Code != 413 || ip.Status != 413 || !strings.Contains(ip.Detail, "1048576 bytes") {
		t.Errorf("internal 413 = status %d, body %+v", rec.Code, ip)
	}
}

// Every route the server registers is behind the limit: an oversized body is
// refused with 413 through Server.Handler() whatever the route, before auth
// and before any handler. The list is the full route table of this server;
// add to it when a route is added.
func TestServerHandler_EveryRouteRefusesAnOversizedBody(t *testing.T) {
	routes := []string{
		"GET /livez",
		"GET /readyz",
		"POST /internal/instances/gpu-abcd1234/ready",
		"POST /internal/instances/gpu-abcd1234/health",
		"POST /internal/instances/gpu-abcd1234/telemetry",
		"GET /internal/instances/gpu-abcd1234/bootstrap",
		"GET /v1/health",
		"GET /v1/openapi.json",
		"GET /v1/gpu-types",
		"GET /v1/pricing",
		"GET /v1/environments",
		"GET /v1/ssh-keys",
		"GET /v1/ssh-keys/key_1",
		"POST /v1/ssh-keys",
		"DELETE /v1/ssh-keys/key_1",
		"GET /v1/registry-credentials",
		"POST /v1/registry-credentials",
		"DELETE /v1/registry-credentials/cred_1",
		"GET /v1/instances",
		"GET /v1/instances/gpu-abcd1234",
		"POST /v1/instances",
		"PATCH /v1/instances/gpu-abcd1234",
		"DELETE /v1/instances/gpu-abcd1234",
		"GET /v1/operations/op_1",
		// Unknown paths get the same treatment.
		"POST /v1/no-such-route",
		"PUT /anything",
	}
	h := NewServer(ServerDeps{}).Handler()
	for _, route := range routes {
		method, path, _ := strings.Cut(route, " ")
		for _, declared := range []bool{true, false} {
			req := httptest.NewRequest(method, path, chunked{io.LimitReader(zeros{}, 8<<20)})
			req.ContentLength = -1
			if declared {
				req.ContentLength = 8 << 20
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Errorf("%s (declared length %v): status %d, want 413", route, declared, rec.Code)
			}
		}
	}
}

// zeros is an endless stream of zero bytes.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// readCounter counts the bytes read through it.
type readCounter struct {
	r io.Reader
	n *int
}

func (c readCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.n += n
	return n, err
}
