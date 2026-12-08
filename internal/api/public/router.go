package public

import (
	"encoding/json"
	"net/http"
)

// RegisterPublicRoutes wires every /v1/* route on the supplied mux.
//
// Currently registered (no auth):
//   - GET /v1/health        — stub liveness probe
//   - GET /v1/openapi.json  — embedded OpenAPI 3.1 spec
//   - GET /v1/gpu-types     — public GPU catalog
//   - GET /v1/pricing       — public pricing catalog
//
// Router-serialization convention: each handler module defines its
// own RegisterXxxRoutes helper so this function stays a thin aggregator.
// Each resource adds ONE LINE here for its own helper.
//
// The function takes the mux as an argument (rather than constructing one
// internally) so api.Server can keep a single source of truth for the mux
// it later dispatches to.
func RegisterPublicRoutes(mux *http.ServeMux, deps PublicDeps) {
	mux.Handle("GET /v1/health", RequestIDMiddleware(http.HandlerFunc(handleHealth)))
	mux.Handle("GET /v1/openapi.json", RequestIDMiddleware(http.HandlerFunc(handleOpenAPISpec)))

	// Public catalog (no auth). Each handler module self-registers
	// via Register*Routes; every resource follows this
	// pattern to limit router.go edits to a single line each.
	RegisterCatalogRoutes(mux, deps)

	// Authenticated SSH-key CRUD. The
	// chain/chainWrite helpers from chain.go wrap each route with the
	// standard ApiKeyAuth → RateLimit → RequireScope (+ Idempotency on
	// writes) middleware stack.
	RegisterSSHKeyRoutes(mux, deps)

	// Custom images — private-registry credential CRUD, scoped under
	// "instances" (see RegisterRegistryCredentialRoutes for why no new scope
	// resource). 503s environment-wide until REGISTRY_CREDENTIALS_KEY is set.
	RegisterRegistryCredentialRoutes(mux, deps)

	// Instance lifecycle + operations FSM. Adds the 5 instance handlers + the
	// GET /v1/operations/{id} polling endpoint that exposes the
	// async-write Operation FSM.
	RegisterInstanceRoutes(mux, deps)

}

// handleHealth is a stub liveness probe. Returns 200 with {"status":"ok"}.
// Replaced by a real health check in a follow-up plan if needed; for now
// it exists so smoke tests can verify the new mux is reachable.
func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
