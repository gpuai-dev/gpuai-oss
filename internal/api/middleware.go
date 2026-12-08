package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
)

// LocalhostOnly restricts access to requests originating from loopback addresses
// (127.0.0.1 or ::1). Non-loopback requests receive a 404 Not Found to avoid
// revealing the endpoint's existence to external scanners.
func LocalhostOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if host != "127.0.0.1" && host != "::1" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// InternalAuthMiddleware protects internal endpoints with a shared token.
// It checks the Authorization header for "Bearer <token>" and returns
// 403 Forbidden if the token is missing or does not match.
func InternalAuthMiddleware(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		// Constant-time, so the response time says nothing about how much
		// of a guessed token was right.
		if subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+token)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// instanceTokenPlaceholder stands in for the stored token when an instance
// does not exist or has none, so the comparison still runs. It is the same
// length as a real token (32 hex characters) and can never authenticate:
// a request that matches it is refused like any other.
const instanceTokenPlaceholder = "00000000000000000000000000000000"

// InstanceTokenAuth validates per-instance Bearer tokens against the database.
// Each GPU instance authenticates itself using the unique internal_token assigned
// during provisioning. The token is sent in the Authorization: Bearer header
// by the cloud-init callback script.
func InstanceTokenAuth(dbPool *db.Pool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Extract instance ID from path.
		instanceID := r.PathValue("id")
		if instanceID == "" {
			writeProblem(w, http.StatusBadRequest, "missing-id", "Instance ID is required")
			return
		}

		// 2. Extract Bearer token from Authorization header.
		auth := r.Header.Get("Authorization")
		if auth == "" || !strings.HasPrefix(auth, "Bearer ") {
			writeProblem(w, http.StatusUnauthorized, "unauthorized", "Authorization required")
			return
		}
		token := strings.TrimPrefix(auth, "Bearer ")

		// 3. Look up instance in the database.
		inst, err := dbPool.GetInstance(r.Context(), instanceID)
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			writeProblem(w, http.StatusInternalServerError, "internal-error",
				"Failed to verify instance token")
			return
		}

		// 4. Verify the token matches the instance's stored internal_token.
		// Compared in constant time, so the response time says nothing about
		// how much of a guessed token was right. An instance with no token
		// on file accepts nothing (an empty stored value must never match
		// the empty token of a bare "Bearer " header).
		//
		// An instance that does not exist gets the same 403 as a wrong
		// token, after the same comparison, so this route cannot be used to
		// find out which instance ids exist. The scripts that call it treat
		// every failure status alike.
		stored := instanceTokenPlaceholder
		known := false
		if err == nil && inst.InternalToken != nil && *inst.InternalToken != "" {
			stored, known = *inst.InternalToken, true
		}
		match := subtle.ConstantTimeCompare([]byte(token), []byte(stored)) == 1
		if !known || !match {
			writeProblem(w, http.StatusForbidden, "forbidden", "Invalid instance token")
			return
		}

		// 5. Token valid -- proceed to handler.
		next.ServeHTTP(w, r)
	})
}
