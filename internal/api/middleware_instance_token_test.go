package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
)

// TestInstanceTokenAuth_AgainstDatabase covers the cases that reach the
// instance lookup: the instance's own token passes and anything else is
// refused. An instance that does not exist is refused exactly like a wrong
// token, so the route does not reveal which instance ids exist.
func TestInstanceTokenAuth_AgainstDatabase(t *testing.T) {
	url := os.Getenv("DATABASE_TEST_URL")
	if url == "" {
		t.Skip("DATABASE_TEST_URL not set")
	}
	ctx := context.Background()
	pool, err := db.NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	stamp := time.Now().Format("20060102150405.000000000")
	orgID, userID, err := pool.EnsureOrgAndUser(ctx,
		"test_org_insttoken_"+stamp, "test_user_insttoken_"+stamp, "insttoken@example.com", "", "", "")
	if err != nil {
		t.Fatalf("ensure org+user: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.PgxPool().Exec(bg, `DELETE FROM instances WHERE org_id = $1`, orgID)
		_, _ = pool.PgxPool().Exec(bg, `DELETE FROM organizations WHERE organization_id = $1`, orgID)
	})
	seed := func(token *string) string {
		b := make([]byte, 4)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		id := "gpu-" + hex.EncodeToString(b)
		inst := db.Instance{
			InstanceID: id, OrgID: orgID, UserID: userID,
			UpstreamProvider: "stub", UpstreamID: "u-" + id, Hostname: id + ".example.com",
			GPUType: "H100_SXM", GPUCount: 1, Tier: "on_demand", Region: "us-east",
			PricePerHour: 2.50, UpstreamPricePerHour: 2.00, Status: "running",
			InternalToken: token,
		}
		if err := pool.CreateInstance(ctx, &inst); err != nil {
			t.Fatalf("seed instance: %v", err)
		}
		return id
	}
	token, other, empty := "0123456789abcdef0123456789abcdef", "ffffffffffffffffffffffffffffffff", ""
	withToken, withOther, withEmpty, withNone := seed(&token), seed(&other), seed(&empty), seed(nil)

	mux := http.NewServeMux()
	mux.Handle("POST /internal/instances/{id}/ready", InstanceTokenAuth(pool, okHandler()))
	call := func(id, authorization string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/internal/instances/"+id+"/ready", nil)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		name          string
		id            string
		authorization string
		want          int
	}{
		{"own token", withToken, "Bearer " + token, http.StatusOK},
		{"wrong token", withToken, "Bearer " + other, http.StatusForbidden},
		{"another instance's token", withOther, "Bearer " + token, http.StatusForbidden},
		{"prefix of the token", withToken, "Bearer " + token[:len(token)-1], http.StatusForbidden},
		{"token with a suffix", withToken, "Bearer " + token + "x", http.StatusForbidden},
		{"empty token", withToken, "Bearer ", http.StatusForbidden},
		{"empty token, empty value on file", withEmpty, "Bearer ", http.StatusForbidden},
		{"empty token, no value on file", withNone, "Bearer ", http.StatusForbidden},
		{"placeholder, no value on file", withNone, "Bearer " + instanceTokenPlaceholder, http.StatusForbidden},
		{"placeholder, empty value on file", withEmpty, "Bearer " + instanceTokenPlaceholder, http.StatusForbidden},
		{"no header", withToken, "", http.StatusUnauthorized},
		{"instance that does not exist", "gpu-doesnotexist00", "Bearer " + token, http.StatusForbidden},
		{"instance that does not exist, placeholder", "gpu-doesnotexist00", "Bearer " + instanceTokenPlaceholder, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := call(tc.id, tc.authorization).Code; got != tc.want {
				t.Errorf("status %d, want %d", got, tc.want)
			}
		})
	}

	// A wrong token and an unknown instance are indistinguishable.
	wrong, unknown := call(withToken, "Bearer "+other), call("gpu-doesnotexist00", "Bearer "+other)
	if wrong.Code != unknown.Code || wrong.Body.String() != unknown.Body.String() {
		t.Errorf("wrong token answered %d %q, unknown instance answered %d %q; want the same response",
			wrong.Code, wrong.Body.String(), unknown.Code, unknown.Body.String())
	}
}

// TestInternalAuthMiddleware_NearMisses: only the exact header passes.
func TestInternalAuthMiddleware_NearMisses(t *testing.T) {
	const token = "test-secret-token"
	handler := InternalAuthMiddleware(token, okHandler())
	for _, tc := range []struct {
		authorization string
		want          int
	}{
		{"Bearer " + token, http.StatusOK},
		{"Bearer " + token + "x", http.StatusForbidden},
		{"Bearer " + token[:len(token)-1], http.StatusForbidden},
		{"bearer " + token, http.StatusForbidden},
		{token, http.StatusForbidden},
		{"Bearer ", http.StatusForbidden},
		{"", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if tc.authorization != "" {
			req.Header.Set("Authorization", tc.authorization)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("Authorization %q: status %d, want %d", tc.authorization, rec.Code, tc.want)
		}
	}
}
