package gpuai

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// testAPIKey is a fake credential. It is deliberately not shaped like a real
// key.
const testAPIKey = "fake-gpuai-key-for-tests"

// fakeHosted imitates the parts of the hosted public API the adapter calls.
// Tests set the fields they care about; everything else has a working
// default.
type fakeHosted struct {
	t  *testing.T
	mu sync.Mutex

	balanceStatus int    // default 200
	balanceBody   string // default: a funded account
	pricingPages  []string
	sshKeys       []sshKey
	createStatus  int    // default 202
	createBody    string // default: a pending operation "op-1"
	operations    []string
	instances     map[string]string // id -> JSON, or "" for 404
	deleteStatus  int               // default 202
	listBody      string

	requests   []string // "METHOD path"
	bodies     map[string][]byte
	idemKeys   []string
	opReads    int
	calls      atomic.Int64
	sshCreates int
}

func newFakeHosted(t *testing.T) (*fakeHosted, *httptest.Server) {
	f := &fakeHosted{t: t, bodies: map[string][]byte{}, instances: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func problemJSON(status int, code string) string {
	return fmt.Sprintf(`{"type":"about:blank","title":"x","status":%d,"detail":"detail text","code":%q,"request_id":"req_1"}`, status, code)
}

func (f *fakeHosted) serve(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := r.Header.Get("Authorization"); got != "Bearer "+testAPIKey {
		f.t.Errorf("%s %s: Authorization = %q", r.Method, r.URL.Path, got)
	}
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	f.requests = append(f.requests, key)
	f.bodies[key] = body
	write := func(status int, s string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, s)
	}
	switch {
	case key == "GET /billing/balance":
		status, b := f.balanceStatus, f.balanceBody
		if status == 0 {
			status = 200
		}
		if b == "" {
			b = `{"balance_cents":2500,"balance_dollars":25}`
		}
		write(status, b)
	case key == "GET /pricing":
		page := 0
		if c := r.URL.Query().Get("cursor"); c != "" {
			fmt.Sscanf(c, "p%d", &page)
		}
		if page >= len(f.pricingPages) {
			write(200, `{"data":[],"next_cursor":null}`)
			return
		}
		write(200, f.pricingPages[page])
	case key == "GET /ssh-keys":
		b, _ := json.Marshal(map[string]any{"data": f.sshKeys, "next_cursor": nil})
		write(200, string(b))
	case key == "POST /ssh-keys":
		f.sshCreates++
		var req struct {
			PublicKey string `json:"public_key"`
		}
		_ = json.Unmarshal(body, &req)
		fp, err := fingerprint(req.PublicKey)
		if err != nil {
			write(422, problemJSON(422, "validation_failed"))
			return
		}
		k := sshKey{ID: fmt.Sprintf("key-%d", len(f.sshKeys)+1), Fingerprint: fp}
		f.sshKeys = append(f.sshKeys, k)
		b, _ := json.Marshal(k)
		write(201, string(b))
	case key == "POST /instances":
		f.idemKeys = append(f.idemKeys, r.Header.Get("Idempotency-Key"))
		status, b := f.createStatus, f.createBody
		if status == 0 {
			status = 202
		}
		if b == "" {
			b = `{"operation_id":"op-1","kind":"instance.create","state":"pending"}`
		}
		write(status, b)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/operations/"):
		if len(f.operations) == 0 {
			write(404, problemJSON(404, "not_found"))
			return
		}
		i := f.opReads
		if i >= len(f.operations) {
			i = len(f.operations) - 1
		}
		f.opReads++
		write(200, f.operations[i])
	case key == "GET /instances":
		b := f.listBody
		if b == "" {
			b = `{"data":[],"next_cursor":null}`
		}
		write(200, b)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/instances/"):
		b := f.instances[strings.TrimPrefix(r.URL.Path, "/instances/")]
		if b == "" {
			write(404, problemJSON(404, "not_found"))
			return
		}
		write(200, b)
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/instances/"):
		status := f.deleteStatus
		if status == 0 {
			status = 202
		}
		if status >= 400 {
			write(status, problemJSON(status, "not_found"))
			return
		}
		write(status, `{"operation_id":"op-del","kind":"instance.delete","state":"pending"}`)
	default:
		f.t.Errorf("unexpected request %s", key)
		write(500, problemJSON(500, "internal_error"))
	}
}

func (f *fakeHosted) seen(req string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == req {
			n++
		}
	}
	return n
}

func (f *fakeHosted) body(req string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal(f.bodies[req], &m); err != nil {
		f.t.Fatalf("no JSON body recorded for %s: %v", req, err)
	}
	return m
}

func newTestAdapter(t *testing.T, srv *httptest.Server, logger *slog.Logger) *Adapter {
	t.Helper()
	return NewAdapter(testAPIKey, logger,
		[]ClientOption{WithBaseURL(srv.URL), WithRetryBackoff(time.Millisecond)},
		WithOperationPollInterval(time.Millisecond),
		WithResolver(func(_ context.Context, host string) (string, error) {
			if host == "ssh.example.com" {
				return "203.0.113.20", nil
			}
			return "", errors.New("no such host")
		}),
	)
}

func testPublicKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " user@example.com"
}

const pricingPage1 = `{"data":[
 {"gpu_type":"rtx_4090","gpu_count":1,"cpu_cores":16,"ram_gb":64,"storage_gb":500,"region":"us-east","tier":"on_demand",
  "price_per_hour":0.44,"available":3,"instant_boot":true,"community":false,"instance_disk_gb":100,"capacity_class":"secure","offering_id":"off-4090"},
 {"gpu_type":"a100_80gb","gpu_count":2,"cpu_cores":32,"ram_gb":256,"storage_gb":0,"region":"eu-west","tier":"on_demand",
  "price_per_hour":3.2,"available":1,"instant_boot":false,"community":true,"instance_disk_gb":0,"capacity_class":"community","offering_id":"off-a100"},
 {"gpu_type":"rtx_4090","gpu_count":1,"region":"us-west","tier":"on_demand","price_per_hour":0.4,"available":0,"instant_boot":true,"community":false},
 {"gpu_type":"not_a_real_gpu","gpu_count":1,"region":"us-west","tier":"on_demand","price_per_hour":1,"available":5,"instant_boot":true,"community":false}
],"next_cursor":"p1"}`

const pricingPage2 = `{"data":[
 {"gpu_type":"h100_sxm","gpu_count":8,"cpu_cores":96,"ram_gb":1024,"storage_gb":2000,"region":"us-east","tier":"on_demand",
  "price_per_hour":19.6,"available":2,"instant_boot":true,"community":false,"capacity_class":"secure","offering_id":"off-h100"},
 {"gpu_type":"l4","gpu_count":1,"region":"us-east","tier":"reserved","price_per_hour":0.3,"available":2,"instant_boot":true,"community":false},
 {"gpu_type":"l4","gpu_count":1,"region":"us-east","tier":"on_demand","price_per_hour":0,"available":2,"instant_boot":true,"community":false}
],"next_cursor":null}`

func TestListAvailable_MapsHostedCatalog(t *testing.T) {
	f, srv := newFakeHosted(t)
	f.pricingPages = []string{pricingPage1, pricingPage2}
	a := newTestAdapter(t, srv, nil)

	got, err := a.ListAvailable(context.Background())
	if err != nil {
		t.Fatalf("ListAvailable: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d offerings, want 3 (no stock, unknown GPU, unknown tier and unpriced rows are skipped): %+v", len(got), got)
	}
	o := got[0]
	want := provider.GPUOffering{
		Provider: "gpuai", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, CPUCores: 16, RAMGB: 64,
		StorageGB: 100, PricePerHour: 0.44, Tier: provider.TierOnDemand, Region: "us-east",
		DatacenterLocation: "us-east", StockStatus: "available", AvailableCount: 3,
		CapacityClass: "secure", UpstreamGPUID: "off-4090",
	}
	if o != want {
		t.Errorf("offering 0 =\n %+v\nwant\n %+v", o, want)
	}
	// Whole-instance price is copied through, never multiplied by gpu_count.
	if got[1].PricePerHour != 3.2 || got[1].GPUCount != 2 {
		t.Errorf("multi-GPU row price/count = %v/%d, want 3.2/2", got[1].PricePerHour, got[1].GPUCount)
	}
	if got[1].CapacityClass != "community" || got[1].ProvisioningEstimateMinutes != slowBootEstimateMinutes {
		t.Errorf("slow community row = %+v", got[1])
	}
	// instance_disk_gb 0 falls back to storage_gb.
	if got[2].StorageGB != 2000 || got[2].GPUType != provider.GPUTypeH100SXM {
		t.Errorf("second-page row = %+v", got[2])
	}
	if n := f.seen("GET /pricing"); n != 2 {
		t.Errorf("pricing requests = %d, want 2 (cursor followed)", n)
	}
}

func TestListAvailable_AccountProbe(t *testing.T) {
	t.Run("empty balance advertises nothing", func(t *testing.T) {
		f, srv := newFakeHosted(t)
		f.pricingPages = []string{pricingPage2}
		f.balanceBody = `{"balance_cents":0}`
		got, err := newTestAdapter(t, srv, nil).ListAvailable(context.Background())
		if err != nil || len(got) != 0 {
			t.Fatalf("got %d offerings, err %v; want none and no error", len(got), err)
		}
		if n := f.seen("GET /pricing"); n != 0 {
			t.Errorf("pricing was read %d times for an unfunded account", n)
		}
	})
	t.Run("rejected key fails the poll", func(t *testing.T) {
		f, srv := newFakeHosted(t)
		f.pricingPages = []string{pricingPage2}
		f.balanceStatus, f.balanceBody = 401, problemJSON(401, "invalid_api_key")
		_, err := newTestAdapter(t, srv, nil).ListAvailable(context.Background())
		if !errors.Is(err, provider.ErrProviderUnavailable) {
			t.Fatalf("err = %v, want ErrProviderUnavailable", err)
		}
	})
	t.Run("key without billing scope still lists", func(t *testing.T) {
		f, srv := newFakeHosted(t)
		f.pricingPages = []string{pricingPage2}
		f.balanceStatus, f.balanceBody = 403, problemJSON(403, "insufficient_scope")
		got, err := newTestAdapter(t, srv, nil).ListAvailable(context.Background())
		if err != nil || len(got) != 1 {
			t.Fatalf("got %d offerings, err %v; want 1", len(got), err)
		}
	})
}

func TestInertWithoutKey(t *testing.T) {
	f, srv := newFakeHosted(t)
	a := NewAdapter("", nil, []ClientOption{WithBaseURL(srv.URL)})

	got, err := a.ListAvailable(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("ListAvailable = %v, %v; want empty, nil", got, err)
	}
	if a.Provisionable() {
		t.Error("Provisionable() = true without a key")
	}
	if _, err := a.Provision(context.Background(), provider.ProvisionRequest{GPUType: provider.GPUTypeRTX4090, GPUCount: 1}); !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("Provision err = %v, want ErrProviderUnavailable", err)
	}
	if _, err := a.GetStatus(context.Background(), "gpu-1", ""); err == nil {
		t.Error("GetStatus succeeded without a key")
	}
	if err := a.Terminate(context.Background(), "gpu-1", ""); err == nil {
		t.Error("Terminate succeeded without a key")
	}
	if _, err := a.ListProvisioned(context.Background()); !errors.Is(err, provider.ErrNotImplemented) {
		t.Errorf("ListProvisioned err = %v, want ErrNotImplemented", err)
	}
	if n := f.calls.Load(); n != 0 {
		t.Fatalf("an adapter with no key made %d network calls", n)
	}
}

func TestProvision_CreatesPinnedCappedInstance(t *testing.T) {
	f, srv := newFakeHosted(t)
	f.pricingPages = []string{pricingPage1}
	f.operations = []string{
		`{"operation_id":"op-1","kind":"instance.create","state":"in_progress"}`,
		`{"operation_id":"op-1","kind":"instance.create","state":"in_progress","resource_id":"gpu-aaaa1111"}`,
	}
	f.instances["gpu-aaaa1111"] = `{"id":"gpu-aaaa1111","status":"allocating","gpu_type":"rtx_4090","gpu_count":1,"region":"us-east","tier":"on_demand","price_per_hour":0.43}`
	a := newTestAdapter(t, srv, nil)
	if _, err := a.ListAvailable(context.Background()); err != nil {
		t.Fatal(err)
	}
	pub := testPublicKey(t)

	res, err := a.Provision(context.Background(), provider.ProvisionRequest{
		InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1,
		Tier: provider.TierOnDemand, Region: "us-east", DatacenterLocation: "us-east",
		SSHPublicKeys: []string{pub}, UpstreamGPUID: "off-4090", MaxCostPerHour: 0.46,
	})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if res.UpstreamID != "gpu-aaaa1111" || res.Provider != "gpuai" || res.Status != "creating" || res.Region != "us-east" {
		t.Errorf("result = %+v", res)
	}
	if res.CostPerHour != 0.43 {
		t.Errorf("CostPerHour = %v, want the hosted instance's 0.43", res.CostPerHour)
	}

	body := f.body("POST /instances")
	if body["gpu_type"] != "rtx_4090" || body["gpu_count"] != float64(1) || body["tier"] != "on_demand" || body["region"] != "us-east" {
		t.Errorf("create body = %v", body)
	}
	if body["offering_id"] != "off-4090" {
		t.Errorf("offering_id = %v, want the advertised row pinned", body["offering_id"])
	}
	if _, sent := body["auto_terminate_hours"]; sent {
		t.Errorf("auto_terminate_hours = %v, want it omitted when no limit is configured", body["auto_terminate_hours"])
	}
	if body["max_price_per_hour"] != 0.46 {
		t.Errorf("max_price_per_hour = %v, want the engine's ceiling 0.46", body["max_price_per_hour"])
	}
	if name, _ := body["name"].(string); !strings.Contains(name, "gpu-1a2b3c4d") {
		t.Errorf("name = %q, want it to carry the instance id", name)
	}
	ids, _ := body["ssh_key_ids"].([]any)
	if len(ids) != 1 || ids[0] != "key-1" {
		t.Errorf("ssh_key_ids = %v, want the registered key", body["ssh_key_ids"])
	}
	if _, has := body["image"]; has {
		t.Errorf("image sent on a default launch: %v", body["image"])
	}
	if len(f.idemKeys) != 1 || !strings.Contains(f.idemKeys[0], "gpu-1a2b3c4d") {
		t.Errorf("Idempotency-Key = %v", f.idemKeys)
	}

	// A second launch with the same key reuses the registered key id.
	f.mu.Lock()
	f.opReads = 0
	f.mu.Unlock()
	if _, err := a.Provision(context.Background(), provider.ProvisionRequest{
		InstanceID: "gpu-22223333", GPUType: provider.GPUTypeRTX4090, GPUCount: 1,
		Tier: provider.TierOnDemand, Region: "us-east", SSHPublicKeys: []string{pub},
	}); err != nil {
		t.Fatalf("second Provision: %v", err)
	}
	if f.sshCreates != 1 {
		t.Errorf("ssh key registered %d times, want once", f.sshCreates)
	}
	if f.idemKeys[0] == f.idemKeys[1] {
		t.Error("two Provision calls shared an Idempotency-Key")
	}
	// No pin and no engine ceiling: nothing to bound the price with.
	if _, has := f.body("POST /instances")["offering_id"]; has {
		t.Error("offering_id sent without a matching advertised row")
	}
}

func TestProvision_ReusesExistingHostedKey(t *testing.T) {
	f, srv := newFakeHosted(t)
	pub := testPublicKey(t)
	fp, err := fingerprint(pub)
	if err != nil {
		t.Fatal(err)
	}
	f.sshKeys = []sshKey{{ID: "key-existing", Fingerprint: fp}}
	f.createBody = `{"operation_id":"op-1","state":"in_progress","resource_id":"gpu-bbbb2222"}`
	a := newTestAdapter(t, srv, nil)
	if _, err := a.Provision(context.Background(), provider.ProvisionRequest{
		InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1,
		Tier: provider.TierOnDemand, SSHPublicKeys: []string{pub},
	}); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if f.sshCreates != 0 {
		t.Errorf("registered a key the account already had")
	}
	if ids, _ := f.body("POST /instances")["ssh_key_ids"].([]any); len(ids) != 1 || ids[0] != "key-existing" {
		t.Errorf("ssh_key_ids = %v", ids)
	}
}

func TestProvision_CustomImage(t *testing.T) {
	f, srv := newFakeHosted(t)
	f.createBody = `{"operation_id":"op-1","state":"in_progress","resource_id":"gpu-cccc3333"}`
	a := newTestAdapter(t, srv, nil)
	if _, err := a.Provision(context.Background(), provider.ProvisionRequest{
		InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand,
		DockerImage:    "docker.io/example/customer:latest",
		PinnedImageRef: "ghcr.io/example/certified@sha256:abc",
		Env:            []provider.EnvVar{{Key: "MODE", Value: "x"}},
		Ports:          []provider.Port{{Port: 22, Protocol: "tcp"}, {Port: 8000, Protocol: "http", Primary: true}},
	}); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	body := f.body("POST /instances")
	if body["image"] != "ghcr.io/example/certified@sha256:abc" {
		t.Errorf("image = %v, want the pinned ref to override the customer image", body["image"])
	}
	if env, _ := body["env"].(map[string]any); env["MODE"] != "x" {
		t.Errorf("env = %v", body["env"])
	}
	if ports, _ := body["ports"].([]any); len(ports) != 1 {
		t.Errorf("ports = %v, want port 22 dropped", body["ports"])
	}
}

func TestProvision_RefusesWhatTheHostedAPICannotCarry(t *testing.T) {
	f, srv := newFakeHosted(t)
	a := newTestAdapter(t, srv, nil)
	base := provider.ProvisionRequest{InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand}

	withScript := base
	withScript.StartupScript = "#!/bin/bash\n"
	if _, err := a.Provision(context.Background(), withScript); !errors.Is(err, provider.ErrNoCapacity) {
		t.Errorf("startup script: err = %v, want ErrNoCapacity", err)
	}
	withAuth := base
	withAuth.DockerImage = "ghcr.io/example/private:1"
	withAuth.RegistryAuth = &provider.RegistryAuth{Registry: "ghcr.io", Username: "u", Password: "p"}
	if _, err := a.Provision(context.Background(), withAuth); !errors.Is(err, provider.ErrNoCapacity) {
		t.Errorf("registry auth: err = %v, want ErrNoCapacity", err)
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("made %d calls for requests that must be refused before anything is created", n)
	}
}

func TestProvision_ErrorMapping(t *testing.T) {
	req := provider.ProvisionRequest{InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand}
	tests := []struct {
		name         string
		createStatus int
		createBody   string
		operations   []string
		want         error
	}{
		{"insufficient balance", 402, problemJSON(402, "insufficient_balance"), nil, provider.ErrAccountUnfunded},
		{"quota exceeded", 402, problemJSON(402, "quota_exceeded"), nil, provider.ErrQuotaExceeded},
		{"region not supported", 403, problemJSON(403, "region_not_supported"), nil, provider.ErrQuotaExceeded},
		{"unknown gpu type", 422, problemJSON(422, "invalid_gpu_type"), nil, provider.ErrInvalidGPUType},
		{"revoked key", 401, problemJSON(401, "invalid_api_key"), nil, provider.ErrProviderUnavailable},
		{"pinned offering gone at submit", 409, problemJSON(409, "offering_unavailable"), nil, provider.ErrNoCapacity},
		{"out of stock after accept", 0, "", []string{
			`{"operation_id":"op-1","state":"failed","error":{"code":"operation_failed","detail":"No capacity is available right now."}}`,
		}, provider.ErrNoCapacity},
		{"pinned offering gone after accept", 0, "", []string{
			`{"operation_id":"op-1","state":"failed","error":{"code":"offering_unavailable","detail":"gone"}}`,
		}, provider.ErrNoCapacity},
		{"price changed after accept", 0, "", []string{
			`{"operation_id":"op-1","state":"failed","error":{"code":"price_changed","detail":"moved","current_price_per_hour":0.61,"max_price_per_hour":0.46}}`,
		}, provider.ErrCostCeilingExceeded},
		{"unfunded after accept", 0, "", []string{
			`{"operation_id":"op-1","state":"failed","error":{"code":"insufficient_balance","detail":"x"}}`,
		}, provider.ErrAccountUnfunded},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeHosted(t)
			f.createStatus, f.createBody, f.operations = tc.createStatus, tc.createBody, tc.operations
			_, err := newTestAdapter(t, srv, nil).Provision(context.Background(), req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "detail text") || strings.Contains(strings.ToLower(err.Error()), "gpuai") {
				t.Errorf("error carries upstream text or the supplier name: %q", err)
			}
			if tc.want == provider.ErrCostCeilingExceeded {
				var ce *provider.CostCeilingError
				if !errors.As(err, &ce) || ce.CheapestCostPerHour != 0.61 || ce.CeilingCostPerHour != 0.46 {
					t.Errorf("CostCeilingError = %+v, want the hosted re-quote 0.61 over 0.46", ce)
				}
			}
		})
	}
}

func TestProvision_DeadlineReturnsOperationReference(t *testing.T) {
	f, srv := newFakeHosted(t)
	f.operations = []string{`{"operation_id":"op-1","state":"in_progress"}`}
	a := newTestAdapter(t, srv, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	res, err := a.Provision(ctx, provider.ProvisionRequest{InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand})
	if err != nil {
		t.Fatalf("Provision: %v (an accepted create must stay tracked, not fail)", err)
	}
	if res.UpstreamID != "op:op-1" {
		t.Fatalf("UpstreamID = %q, want the operation reference", res.UpstreamID)
	}

	// Still pending: creating, and not terminable yet.
	st, err := a.GetStatus(context.Background(), res.UpstreamID, "")
	if err != nil || st.Status != "creating" {
		t.Fatalf("status = %+v, %v; want creating", st, err)
	}
	if err := a.Terminate(context.Background(), res.UpstreamID, ""); err == nil {
		t.Fatal("Terminate of a create with no instance yet returned nil; the engine must retry it")
	}

	// The instance appears: the reference now resolves for status and terminate.
	f.mu.Lock()
	f.operations = []string{`{"operation_id":"op-1","state":"succeeded","resource_id":"gpu-dddd4444"}`}
	f.opReads = 0
	f.instances["gpu-dddd4444"] = `{"id":"gpu-dddd4444","status":"starting","price_per_hour":0.44}`
	f.mu.Unlock()
	st, err = a.GetStatus(context.Background(), res.UpstreamID, "")
	if err != nil || st.Status != "creating" || st.UpstreamID != "op:op-1" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if err := a.Terminate(context.Background(), res.UpstreamID, ""); err != nil {
		t.Fatalf("Terminate: %v", err)
	}
	if n := f.seen("DELETE /instances/gpu-dddd4444"); n != 1 {
		t.Errorf("delete calls = %d, want 1", n)
	}

	// The create failed without ever producing an instance.
	f.mu.Lock()
	f.operations = []string{`{"operation_id":"op-1","state":"failed","error":{"code":"operation_failed","detail":"x"}}`}
	f.mu.Unlock()
	st, err = a.GetStatus(context.Background(), res.UpstreamID, "")
	if err != nil || st.Status != "error" {
		t.Fatalf("status = %+v, %v; want error", st, err)
	}
	if err := a.Terminate(context.Background(), res.UpstreamID, ""); err != nil {
		t.Fatalf("Terminate of a failed create: %v, want nil", err)
	}
}

func TestGetStatus_Mapping(t *testing.T) {
	tests := []struct {
		hosted, want string
	}{
		{"allocating", "creating"}, {"starting", "creating"}, {"running", "running"},
		{"unreachable", "running"}, {"stopping", "terminated"}, {"stopped", "terminated"},
		{"terminated", "terminated"}, {"error", "error"}, {"something_new", "creating"},
	}
	for _, tc := range tests {
		t.Run(tc.hosted, func(t *testing.T) {
			f, srv := newFakeHosted(t)
			f.instances["gpu-1"] = fmt.Sprintf(`{"id":"gpu-1","status":%q,"price_per_hour":0.44,"boot_phase":"pulling_image",
			  "connection":{"hostname":"ssh.example.com","port":31022,"ssh_command":"ssh -p 31022 root@ssh.example.com"}}`, tc.hosted)
			st, err := newTestAdapter(t, srv, nil).GetStatus(context.Background(), "gpu-1", "us-east")
			if err != nil {
				t.Fatalf("GetStatus: %v", err)
			}
			if st.Status != tc.want || st.UpstreamID != "gpu-1" || st.CostPerHour != 0.44 {
				t.Errorf("status = %+v, want %s", st, tc.want)
			}
			if tc.want == "running" {
				if st.IP != "203.0.113.20" || len(st.Ports) != 1 || st.Ports[0].PrivatePort != 22 || st.Ports[0].PublicPort != 31022 {
					t.Errorf("ssh endpoint = %s %+v, want 203.0.113.20 with 22 mapped to 31022", st.IP, st.Ports)
				}
			} else if st.IP != "" || len(st.Ports) != 0 {
				t.Errorf("non-running status carries an address: %+v", st)
			}
		})
	}
}

func TestGetStatus_EdgeCases(t *testing.T) {
	f, srv := newFakeHosted(t)
	a := newTestAdapter(t, srv, nil)

	// Gone upstream reads as terminated.
	st, err := a.GetStatus(context.Background(), "gpu-missing", "")
	if err != nil || st.Status != "terminated" {
		t.Fatalf("404 status = %+v, %v; want terminated", st, err)
	}
	// Running with no connection yet, or a host that does not resolve: no address.
	f.instances["gpu-2"] = `{"id":"gpu-2","status":"running","connection":null}`
	f.instances["gpu-3"] = `{"id":"gpu-3","status":"running","connection":{"hostname":"unknown.example.com","port":22}}`
	for _, id := range []string{"gpu-2", "gpu-3"} {
		st, err = a.GetStatus(context.Background(), id, "")
		if err != nil || st.Status != "running" || st.IP != "" {
			t.Errorf("%s status = %+v, %v; want running with no address", id, st, err)
		}
	}
	// An IP literal needs no lookup and a missing port defaults to 22.
	f.instances["gpu-4"] = `{"id":"gpu-4","status":"running","connection":{"hostname":"203.0.113.9"}}`
	a.resolve = resolveHost
	st, err = a.GetStatus(context.Background(), "gpu-4", "")
	if err != nil || st.IP != "203.0.113.9" || st.Ports[0].PublicPort != 22 {
		t.Errorf("ip literal status = %+v, %v", st, err)
	}
}

func TestTerminate(t *testing.T) {
	f, srv := newFakeHosted(t)
	a := newTestAdapter(t, srv, nil)
	if err := a.Terminate(context.Background(), "gpu-1", "us-east"); err != nil {
		t.Fatalf("Terminate: %v", err)
	}
	if n := f.seen("DELETE /instances/gpu-1"); n != 1 {
		t.Errorf("delete calls = %d, want 1", n)
	}
	// Already gone is success.
	f.deleteStatus = 404
	if err := a.Terminate(context.Background(), "gpu-1", ""); err != nil {
		t.Errorf("Terminate of a missing instance: %v, want nil", err)
	}
	// Any other refusal is an error the engine retries.
	f.deleteStatus = 409
	if err := a.Terminate(context.Background(), "gpu-1", ""); err == nil {
		t.Error("Terminate swallowed a 409")
	}
}

func TestListProvisioned_OnlyOurLiveInstances(t *testing.T) {
	f, srv := newFakeHosted(t)
	f.listBody = `{"data":[
	  {"id":"gpu-aaaa1111","name":"gpu-1a2b3c4d","status":"running","region":"us-east"},
	  {"id":"gpu-bbbb2222","name":"my dashboard box","status":"running","region":"us-east"},
	  {"id":"gpu-cccc3333","name":null,"status":"running","region":"us-east"},
	  {"id":"gpu-dddd4444","name":"gpu-99998888","status":"stopped","region":"eu-west"}
	],"next_cursor":null}`
	got, err := newTestAdapter(t, srv, nil).ListProvisioned(context.Background())
	if err != nil {
		t.Fatalf("ListProvisioned: %v", err)
	}
	if len(got) != 1 || got[0].UpstreamID != "gpu-aaaa1111" || got[0].Name != "gpu-1a2b3c4d" || got[0].Status != "running" {
		t.Fatalf("got %+v, want only the live instance this deployment named", got)
	}
}

func TestRateLimitAndRetry(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, problemJSON(429, "rate_limited"))
		case 2:
			w.WriteHeader(503)
		default:
			_, _ = io.WriteString(w, `{"id":"gpu-1","status":"starting"}`)
		}
	}))
	defer srv.Close()
	a := newTestAdapter(t, srv, nil)
	st, err := a.GetStatus(context.Background(), "gpu-1", "")
	if err != nil || st.Status != "creating" {
		t.Fatalf("status = %+v, %v; want success after a 429 and a 503", st, err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}

	// A 4xx other than 429 is not retried.
	calls.Store(0)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(403)
		_, _ = io.WriteString(w, problemJSON(403, "insufficient_scope"))
	}))
	defer srv2.Close()
	if _, err := newTestAdapter(t, srv2, nil).GetStatus(context.Background(), "gpu-1", ""); err == nil {
		t.Fatal("403 returned no error")
	}
	if calls.Load() != 1 {
		t.Errorf("a 403 was sent %d times, want once", calls.Load())
	}

	// Persistent 5xx gives up after the attempt budget and reports the
	// supplier as unavailable.
	calls.Store(0)
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(502)
	}))
	defer srv3.Close()
	_, err = newTestAdapter(t, srv3, nil).GetStatus(context.Background(), "gpu-1", "")
	if !errors.Is(err, provider.ErrProviderUnavailable) || calls.Load() != maxRetryAttempts {
		t.Errorf("err = %v after %d calls, want ErrProviderUnavailable after %d", err, calls.Load(), maxRetryAttempts)
	}
}

func TestRetryAfterIsCapped(t *testing.T) {
	if got := parseRetryAfter("3600"); got != maxRetryAfter {
		t.Errorf("parseRetryAfter(3600) = %v, want the %v cap", got, maxRetryAfter)
	}
	if got := parseRetryAfter(""); got != 5*time.Second {
		t.Errorf("parseRetryAfter(\"\") = %v, want 5s", got)
	}
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Errorf("parseRetryAfter(2) = %v", got)
	}
}

func TestTimeoutIsHonored(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := newTestAdapter(t, srv, nil).GetStatus(ctx, "gpu-1", "")
	if err == nil {
		t.Fatal("a hung upstream returned no error")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("call took %v, want it bounded by the context deadline", time.Since(start))
	}
}

// TestAPIKeyNeverLogged drives every call path, including error paths whose
// upstream body echoes the key, and asserts the key reaches neither the log
// nor any returned error.
func TestAPIKeyNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	prev := slog.Default()
	slog.SetDefault(logger)
	defer slog.SetDefault(prev)

	f, srv := newFakeHosted(t)
	f.pricingPages = []string{pricingPage1}
	f.createBody = `{"operation_id":"op-1","state":"in_progress","resource_id":"gpu-aaaa1111"}`
	f.instances["gpu-aaaa1111"] = `{"id":"gpu-aaaa1111","status":"running","connection":{"hostname":"ssh.example.com","port":22}}`
	a := newTestAdapter(t, srv, logger)
	ctx := context.Background()
	var errs []error
	keep := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	_, err := a.ListAvailable(ctx)
	keep(err)
	_, err = a.Provision(ctx, provider.ProvisionRequest{InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand, SSHPublicKeys: []string{testPublicKey(t)}})
	keep(err)
	_, err = a.GetStatus(ctx, "gpu-aaaa1111", "")
	keep(err)
	keep(a.Terminate(ctx, "gpu-aaaa1111", ""))
	_, err = a.ListProvisioned(ctx)
	keep(err)

	// Error paths: an upstream that echoes the Authorization header back, and
	// an unreachable endpoint.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"code":"validation_failed","detail":"bad header `+r.Header.Get("Authorization")+`"}`)
	}))
	defer echo.Close()
	b := newTestAdapter(t, echo, logger)
	_, err = b.ListAvailable(ctx)
	keep(err)
	_, err = b.Provision(ctx, provider.ProvisionRequest{InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1, Tier: provider.TierOnDemand})
	keep(err)
	_, err = b.GetStatus(ctx, "gpu-1", "")
	keep(err)
	keep(b.Terminate(ctx, "gpu-1", ""))
	dead := NewAdapter(testAPIKey, logger, []ClientOption{WithBaseURL("http://127.0.0.1:1"), WithRetryBackoff(time.Millisecond)})
	_, err = dead.ListAvailable(ctx)
	keep(err)

	if len(errs) < 5 {
		t.Fatalf("only %d errors collected; the error paths did not run", len(errs))
	}
	for _, e := range errs {
		if strings.Contains(e.Error(), testAPIKey) {
			t.Errorf("API key in a returned error: %v", e)
		}
	}
	if logs.Len() == 0 {
		t.Fatal("nothing was logged; the test would pass vacuously")
	}
	if strings.Contains(logs.String(), testAPIKey) {
		t.Errorf("API key found in the logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "[redacted]") {
		t.Errorf("expected the echoed key to be redacted in the error-body log line:\n%s", logs.String())
	}
}

// TestListAvailable_LiveCatalogFixture maps a recorded response of the real
// hosted catalog. testdata/pricing_live.json holds rows returned by
// GET https://api.gpu.ai/v1/pricing on 2026-12-07, unedited: one row for
// every GPU type and every region listed that day, plus VM, slow-boot,
// multi-GPU and unreported-spec rows. It pins the field names, units and
// value shapes the adapter depends on to what the hosted API really sends.
func TestListAvailable_LiveCatalogFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/pricing_live.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) < 30 {
		t.Fatalf("fixture has %d rows", len(page.Data))
	}
	f, srv := newFakeHosted(t)
	f.pricingPages = []string{string(raw)}
	a := newTestAdapter(t, srv, nil)
	got, err := a.ListAvailable(context.Background())
	if err != nil {
		t.Fatalf("ListAvailable: %v", err)
	}
	// Every live row is placeable: a known GPU type, a known tier, stock and
	// a price. A row the mapping drops means the hosted API and the adapter
	// have drifted apart.
	if len(got) != len(page.Data) {
		t.Fatalf("mapped %d of %d live rows", len(got), len(page.Data))
	}
	ids := map[string]bool{}
	for i, o := range got {
		src := page.Data[i]
		num := func(k string) float64 { v, _ := src[k].(float64); return v }
		str := func(k string) string { v, _ := src[k].(string); return v }
		if o.Provider != ProviderName || string(o.GPUType) != str("gpu_type") || o.Region != str("region") ||
			string(o.Tier) != str("tier") || o.CapacityClass != str("capacity_class") {
			t.Errorf("row %d identity = %+v, source %v", i, o, src)
		}
		// price_per_hour is dollars per hour for the whole instance, and is
		// copied through untouched.
		if o.PricePerHour != num("price_per_hour") || o.GPUCount != int(num("gpu_count")) ||
			o.AvailableCount != int(num("available")) || o.CPUCores != int(num("cpu_cores")) || o.RAMGB != int(num("ram_gb")) {
			t.Errorf("row %d numbers = %+v, source %v", i, o, src)
		}
		// The disk a launch receives is instance_disk_gb. Every live row
		// reports it, while storage_gb is 0 on many.
		if num("instance_disk_gb") <= 0 || o.StorageGB != int(num("instance_disk_gb")) {
			t.Errorf("row %d disk = %d, source instance_disk_gb %v", i, o.StorageGB, src["instance_disk_gb"])
		}
		// offering_id is the launch pin. It is present on every live row and
		// unique.
		if o.UpstreamGPUID == "" || o.UpstreamGPUID != str("offering_id") || ids[o.UpstreamGPUID] {
			t.Errorf("row %d offering id %q (source %q)", i, o.UpstreamGPUID, str("offering_id"))
		}
		ids[o.UpstreamGPUID] = true
		if instant, _ := src["instant_boot"].(bool); instant != (o.ProvisioningEstimateMinutes == 0) {
			t.Errorf("row %d instant_boot %v but estimate %d", i, instant, o.ProvisioningEstimateMinutes)
		}
		if _, ok := a.row(o.UpstreamGPUID); !ok {
			t.Errorf("row %d is not pinnable after the poll", i)
		}
	}
}

// TestLiveGPUTypesAreKnown checks every GPU type the hosted platform listed
// on 2026-12-07 (GET https://api.gpu.ai/v1/gpu-types, recorded unedited in
// testdata/gpu_types_live.json) against this engine's GPU types. A hosted
// type the engine does not know is dropped from the catalog without a word,
// so the two lists must agree, VRAM included.
func TestLiveGPUTypesAreKnown(t *testing.T) {
	raw, err := os.ReadFile("testdata/gpu_types_live.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []struct {
			GPUType string `json:"gpu_type"`
			VRAMGB  int    `json:"vram_gb"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) < 30 {
		t.Fatalf("fixture has %d GPU types", len(page.Data))
	}
	for _, g := range page.Data {
		gt, ok := provider.CanonicalizeGPUType(g.GPUType)
		if !ok || string(gt) != g.GPUType {
			t.Errorf("hosted GPU type %q is not a known engine type (got %q, %v)", g.GPUType, gt, ok)
			continue
		}
		if got := provider.VRAMByGPUType(gt); got != g.VRAMGB {
			t.Errorf("%s: engine VRAM %d GB, hosted %d GB", g.GPUType, got, g.VRAMGB)
		}
	}
}

// TestProvision_SendsRuntimeLimit covers GPUAI_CLOUD_AUTO_TERMINATE_HOURS:
// every create carries the limit, so the hosted platform ends the machine
// even if this server can no longer terminate it.
func TestProvision_SendsRuntimeLimit(t *testing.T) {
	for _, tc := range []struct{ configured, want int }{{24, 24}, {5000, MaxAutoTerminateHours}} {
		f, srv := newFakeHosted(t)
		f.pricingPages = []string{pricingPage1}
		f.operations = []string{`{"operation_id":"op-1","kind":"instance.create","state":"in_progress","resource_id":"gpu-aaaa1111"}`}
		f.instances["gpu-aaaa1111"] = `{"id":"gpu-aaaa1111","status":"allocating","region":"us-east","price_per_hour":0.44}`
		a := NewAdapter(testAPIKey, nil,
			[]ClientOption{WithBaseURL(srv.URL), WithRetryBackoff(time.Millisecond)},
			WithOperationPollInterval(time.Millisecond), WithAutoTerminateHours(tc.configured))
		if _, err := a.ListAvailable(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Provision(context.Background(), provider.ProvisionRequest{
			InstanceID: "gpu-1a2b3c4d", GPUType: provider.GPUTypeRTX4090, GPUCount: 1,
			Tier: provider.TierOnDemand, Region: "us-east", UpstreamGPUID: "off-4090",
		}); err != nil {
			t.Fatalf("Provision: %v", err)
		}
		if got := f.body("POST /instances")["auto_terminate_hours"]; got != float64(tc.want) {
			t.Errorf("configured %d: auto_terminate_hours = %v, want %d", tc.configured, got, tc.want)
		}
	}
}
