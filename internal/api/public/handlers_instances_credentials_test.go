// The instance web-console basic-auth password must be REDACTED by
// default from every public read surface. The only way to obtain it is the
// explicit opt-in `GET /v1/instances/{id}?include=credentials` — the list
// endpoint never honors the param, and invalid values are a 400
// validation_failed (mirroring the ?status filter convention).
//
// These are never-again pins in the operations_credential_surface_test.go
// style: they assert on the literal wire substrings ("app_password", the
// seeded password value) so a future handler re-adding the field fails loudly.

package public_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/api/public"
	"github.com/gpuai-dev/gpuai-oss/internal/db"
)

// seedCredentialInstance seeds the stub store with a running template
// instance that carries the persisted v74 basic-auth credential and every
// field required for instanceToPublic to build the full connection block
// (FRP port + template + terminal port).
func seedCredentialInstance(instStore *stubInstanceStore, instID, user, pass string) {
	frpPort := 10005
	termPort := 7681
	tmpl := "comfyui"
	instStore.put(&db.Instance{
		InstanceID:    instID,
		OrgID:         "org-A",
		Status:        "running",
		GPUType:       "rtx4090",
		GPUCount:      1,
		Tier:          "on_demand",
		Region:        "us-west",
		FRPRemotePort: &frpPort,
		TerminalPort:  &termPort,
		TemplateID:    &tmpl,
		AppAuthUser:   &user,
		AppAuthPass:   &pass,
		CreatedAt:     time.Now().UTC(),
	})
}

func TestGetInstance_RedactsPasswordByDefault(t *testing.T) {
	const (
		instID = "gpu-cred1"
		pass   = "s3cret-pass"
	)
	instStore := newStubInstanceStore()
	seedCredentialInstance(instStore, instID, "gpuai", pass)
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	w := invokeInstance(t, deps, http.MethodGet, "/v1/instances/"+instID, "org-A", "user-A", "ak-1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get instance: got %d, want 200; body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	// Non-secret connection surfaces stay.
	for _, keep := range []string{"app_user", "app_url", "terminal_url"} {
		if !strings.Contains(body, keep) {
			t.Errorf("plain read lost non-secret field %q: %s", keep, body)
		}
	}
	// The password — key and value — must be gone.
	for _, leak := range []string{"app_password", pass} {
		if strings.Contains(body, leak) {
			t.Errorf("plain read leaked %q (never-again pin): %s", leak, body)
		}
	}
}

func TestGetInstance_IncludeCredentialsReturnsPassword(t *testing.T) {
	const (
		instID = "gpu-cred2"
		pass   = "s3cret-pass-optin"
	)
	instStore := newStubInstanceStore()
	seedCredentialInstance(instStore, instID, "gpuai", pass)
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	w := invokeInstance(t, deps, http.MethodGet, "/v1/instances/"+instID+"?include=credentials", "org-A", "user-A", "ak-1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get instance with include=credentials: got %d, want 200; body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "app_password") || !strings.Contains(body, pass) {
		t.Errorf("opt-in read missing app_password/%q: %s", pass, body)
	}
}

func TestListInstances_NeverReturnsPassword(t *testing.T) {
	const (
		instID = "gpu-cred3"
		pass   = "s3cret-pass-list"
	)
	instStore := newStubInstanceStore()
	seedCredentialInstance(instStore, instID, "gpuai", pass)
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	// Even with the param, the list must not return the password.
	for _, target := range []string{"/v1/instances", "/v1/instances?include=credentials"} {
		w := invokeInstance(t, deps, http.MethodGet, target, "org-A", "user-A", "ak-1", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("list %s: got %d, want 200; body=%s", target, w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, instID) {
			t.Fatalf("list %s did not return the seeded instance: %s", target, body)
		}
		for _, leak := range []string{"app_password", pass} {
			if strings.Contains(body, leak) {
				t.Errorf("list %s leaked %q (never-again pin): %s", target, leak, body)
			}
		}
	}
}

func TestGetInstance_InvalidIncludeIs400(t *testing.T) {
	const instID = "gpu-cred4"
	instStore := newStubInstanceStore()
	seedCredentialInstance(instStore, instID, "gpuai", "whatever")
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	w := invokeInstance(t, deps, http.MethodGet, "/v1/instances/"+instID+"?include=bogus", "org-A", "user-A", "ak-1", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("include=bogus: got %d, want 400; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "validation_failed") {
		t.Errorf("include=bogus problem body missing code validation_failed: %s", w.Body.String())
	}
}

// credentialKey builds an API key with the given stored scopes.
func credentialKey(scopes string) *public.APIKey {
	return &public.APIKey{APIKeyID: "ak-scope", OrgID: "org-A", UserID: "user-A", Scopes: json.RawMessage(scopes)}
}

// withheldBody decodes an instance response and returns its connection block
// as a generic map, so the test sees exactly the keys on the wire.
func withheldBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body struct {
		Connection map[string]any `json:"connection"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode instance: %v", err)
	}
	if body.Connection == nil {
		t.Fatalf("response has no connection block: %s", raw)
	}
	return body.Connection
}

// assertWithheld checks the response a key without instances:write gets for
// ?include=credentials: the ordinary 200 with every non-secret connection
// field, no password under any name, and the marker saying why.
func assertWithheld(t *testing.T, code int, raw []byte, pass string) {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("got %d, want 200; body=%s", code, raw)
	}
	if strings.Contains(string(raw), pass) || strings.Contains(string(raw), `"app_password"`) {
		t.Fatalf("response carries the password: %s", raw)
	}
	conn := withheldBody(t, raw)
	for _, keep := range []string{"hostname", "port", "ssh_command", "app_url", "terminal_url", "app_user"} {
		if _, ok := conn[keep]; !ok {
			t.Errorf("connection lost non-secret field %q: %s", keep, raw)
		}
	}
	marker, ok := conn["credentials_withheld"].(map[string]any)
	if !ok {
		t.Fatalf("connection has no credentials_withheld object: %s", raw)
	}
	if marker["reason"] != "insufficient_scope" || marker["required_scope"] != "instances:write" {
		t.Errorf("marker = %v, want reason insufficient_scope and required_scope instances:write", marker)
	}
	if detail, _ := marker["detail"].(string); !strings.Contains(detail, "read-only for instances") {
		t.Errorf("marker detail %q does not explain the key is read-only", detail)
	}
	if len(marker) != 3 {
		t.Errorf("marker has unexpected members: %v", marker)
	}
}

// TestGetInstance_IncludeCredentialsNeedsWriteScope: the web-console password
// is a shell on the instance, so it is returned only to a key with
// instances:write. A key that can only read instances gets the ordinary 200
// for ?include=credentials, without the password and with an explicit
// connection.credentials_withheld marker (never a 403: clients already in the
// field send the opt-in on every detail read). The plain read is unaffected.
func TestGetInstance_IncludeCredentialsNeedsWriteScope(t *testing.T) {
	const (
		instID = "gpu-cred5"
		pass   = "s3cret-scope-gate"
	)
	instStore := newStubInstanceStore()
	seedCredentialInstance(instStore, instID, "gpuai", pass)
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	for _, tc := range []struct {
		name      string
		scopes    string
		wantCreds bool
	}{
		{"read_only shortcut", `{"read_only":true}`, false},
		{"instances read", `{"instances":"read"}`, false},
		{"instances read, other resources write", `{"instances":"read","ssh_keys":"write","billing":"write"}`, false},
		{"instances none", `{"instances":"none","ssh_keys":"read"}`, false},
		{"unparseable scopes", `not json`, false},
		{"empty scopes", ``, false},
		{"instances write", `{"instances":"write"}`, true},
		{"standard shortcut (member device login)", `{"standard":true}`, true},
		{"full_access shortcut (admin device login)", `{"full_access":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := credentialKey(tc.scopes)
			w := invokeInstanceAs(t, deps, http.MethodGet, "/v1/instances/"+instID+"?include=credentials", key, nil)
			body := w.Body.String()
			if tc.wantCreds {
				// Exactly today's response: the password, and no marker.
				if w.Code != http.StatusOK || !strings.Contains(body, `"app_password":"`+pass+`"`) {
					t.Fatalf("write-capable key: got %d, want 200 with the password; body=%s", w.Code, body)
				}
				if strings.Contains(body, "credentials_withheld") {
					t.Errorf("write-capable key got a withheld marker: %s", body)
				}
				return
			}
			assertWithheld(t, w.Code, w.Body.Bytes(), pass)
		})
	}

	// The same read-only key still reads the instance without the opt-in.
	// Nothing was asked for, so nothing is marked as withheld.
	for _, scopes := range []string{`{"read_only":true}`, `{"instances":"read"}`} {
		w := invokeInstanceAs(t, deps, http.MethodGet, "/v1/instances/"+instID, credentialKey(scopes), nil)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "terminal_url") {
			t.Fatalf("plain read with %s: got %d, want 200 with the connection block; body=%s", scopes, w.Code, body)
		}
		for _, absent := range []string{"app_password", pass, "credentials_withheld"} {
			if strings.Contains(body, absent) {
				t.Errorf("plain read with %s carries %q: %s", scopes, absent, body)
			}
		}
	}
}

// TestGetInstance_NoMarkerWhenThereIsNoPassword: the marker means "a password
// exists and was left out". An instance with no stored login, or one that is
// not running, has nothing to withhold and gets no marker.
func TestGetInstance_NoMarkerWhenThereIsNoPassword(t *testing.T) {
	frpPort := 10007
	instStore := newStubInstanceStore()
	instStore.put(&db.Instance{
		InstanceID: "gpu-nologin", OrgID: "org-A", Status: "running", GPUType: "rtx4090",
		GPUCount: 1, Tier: "on_demand", Region: "us-west", FRPRemotePort: &frpPort, CreatedAt: time.Now().UTC(),
	})
	user, pass := "gpuai", "s3cret-not-running"
	instStore.put(&db.Instance{
		InstanceID: "gpu-booting", OrgID: "org-A", Status: "booting", GPUType: "rtx4090",
		GPUCount: 1, Tier: "on_demand", Region: "us-west", FRPRemotePort: &frpPort,
		AppAuthUser: &user, AppAuthPass: &pass, CreatedAt: time.Now().UTC(),
	})
	deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
	deps.Config.FRPPublicHost = "frp.example.com"

	for _, id := range []string{"gpu-nologin", "gpu-booting"} {
		w := invokeInstanceAs(t, deps, http.MethodGet, "/v1/instances/"+id+"?include=credentials", credentialKey(`{"read_only":true}`), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: got %d, want 200; body=%s", id, w.Code, w.Body.String())
		}
		for _, absent := range []string{"credentials_withheld", "app_password", pass} {
			if strings.Contains(w.Body.String(), absent) {
				t.Errorf("%s: response carries %q: %s", id, absent, w.Body.String())
			}
		}
	}
}

// TestGetInstance_CredentialsScopeGateThroughRealChain drives the registered
// route (auth middleware, rate limit, RequireScope) with a real stored key, so
// the gate is proven on the path production uses and not only on the handler:
// a read-only key passes the route's instances:read check and gets the 200
// with the marker; a write key gets the password as before.
func TestGetInstance_CredentialsScopeGateThroughRealChain(t *testing.T) {
	const (
		instID = "gpu-cred6"
		pass   = "s3cret-chain-gate"
	)
	for _, tc := range []struct {
		name      string
		scopes    string
		wantCreds bool
	}{
		{"read only key", `{"read_only":true}`, false},
		{"instances read key", `{"instances":"read"}`, false},
		{"write key", `{"instances":"write"}`, true},
		{"full access key", `{"full_access":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instStore := newStubInstanceStore()
			seedCredentialInstance(instStore, instID, "gpuai", pass)
			deps := instanceTestDeps(newStubOperationStore(), instStore, &stubEngine{})
			deps.Config.FRPPublicHost = "frp.example.com"
			mux, bearer := chainedInstanceMux(t, deps, tc.scopes)

			get := func(target string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, target, nil)
				req.Header.Set("Authorization", "Bearer "+bearer)
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				return w
			}

			w := get("/v1/instances/" + instID + "?include=credentials")
			if tc.wantCreds {
				if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), pass) || strings.Contains(w.Body.String(), "credentials_withheld") {
					t.Fatalf("write key: got %d, want 200 with the password and no marker; body=%s", w.Code, w.Body.String())
				}
			} else {
				assertWithheld(t, w.Code, w.Body.Bytes(), pass)
			}
			// Every key here may read the instance and the list; neither
			// returns the password or a marker, with or without the param.
			for _, target := range []string{"/v1/instances/" + instID, "/v1/instances", "/v1/instances?include=credentials"} {
				w := get(target)
				if w.Code != http.StatusOK {
					t.Fatalf("GET %s: got %d, want 200; body=%s", target, w.Code, w.Body.String())
				}
				for _, absent := range []string{"app_password", pass, "credentials_withheld"} {
					if strings.Contains(w.Body.String(), absent) {
						t.Errorf("GET %s carries %q: %s", target, absent, w.Body.String())
					}
				}
			}
		})
	}
}

// chainedInstanceMux registers the instance routes with their real middleware
// chain and one stored API key carrying the given scopes; it returns the mux
// and the bearer token for that key.
func chainedInstanceMux(t *testing.T, deps public.PublicDeps, scopes string) (*http.ServeMux, string) {
	t.Helper()
	raw := "gpuai_live_" + "credscopegatetestkey0001"
	hash := public.HashKey(raw)
	deps = public.PublicDepsWithAPIKeyLookup(deps, &stubLookup{
		keyHash: hash,
		row: &db.APIKey{
			APIKeyID: "ak-chain", OrgID: "org-A", UserID: "user-A",
			KeyHash: hash, KeyPrefix: "gpuai_live_cred", Last4: "0001",
			Scopes: json.RawMessage(scopes),
		},
	})
	mux := http.NewServeMux()
	public.RegisterInstanceRoutes(mux, deps)
	return mux, raw
}
