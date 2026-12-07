package cliauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeKey is a made-up credential, deliberately not shaped like a real key.
const fakeKey = "fake-device-flow-key"

// deviceServer imitates GPU.ai's device authorization endpoints. polls is the
// sequence of poll answers as (status, body); the last one repeats.
func deviceServer(t *testing.T, polls [][2]any) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/device":
			if r.Method != http.MethodPost {
				t.Errorf("start method = %s", r.Method)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "dev-code-1",
				"user_code":                 "ABCD-EFGH",
				"verification_uri":          srv.URL + "/cloud/auth/device",
				"verification_uri_complete": srv.URL + "/cloud/auth/device?code=ABCD-EFGH",
				"expires_in":                600,
				"interval":                  5,
			})
		case "/api/v1/auth/device/poll":
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["device_code"] != "dev-code-1" {
				t.Errorf("poll device_code = %q", req["device_code"])
			}
			i := int(n.Add(1)) - 1
			if i >= len(polls) {
				i = len(polls) - 1
			}
			w.WriteHeader(polls[i][0].(int))
			_, _ = io.WriteString(w, polls[i][1].(string))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

const (
	pollPending = `{"code":"authorization_pending"}`
	pollSlow    = `{"code":"slow_down","interval":5}`
	pollDenied  = `{"code":"access_denied"}`
	pollExpired = `{"code":"expired_token"}`
	pollOK      = `{"api_key":"` + fakeKey + `","key_prefix":"fake","last4":"-key"}`
)

// flowOpts returns options with no real sleeping, recording the waits.
func flowOpts(srv *httptest.Server, out io.Writer, slept *[]time.Duration) DeviceFlowOpts {
	return DeviceFlowOpts{
		LoginBaseURL: srv.URL,
		Out:          out,
		Sleep: func(_ context.Context, d time.Duration) error {
			if slept != nil {
				*slept = append(*slept, d)
			}
			return nil
		},
	}
}

func TestRunDeviceFlow_Success(t *testing.T) {
	srv, polls := deviceServer(t, [][2]any{{200, pollOK}})
	var out bytes.Buffer
	var opened string
	opts := flowOpts(srv, &out, nil)
	opts.OpenBrowser = func(u string) error { opened = u; return nil }

	res, err := RunDeviceFlow(context.Background(), opts)
	if err != nil {
		t.Fatalf("RunDeviceFlow: %v", err)
	}
	if res.APIKey != fakeKey || res.Last4 != "-key" {
		t.Errorf("result = %+v", res)
	}
	want := srv.URL + "/cloud/auth/device?code=ABCD-EFGH"
	if opened != want {
		t.Errorf("browser opened %q, want %q", opened, want)
	}
	// Headless use: the URL and the code are printed as well.
	if !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "ABCD-EFGH") {
		t.Errorf("URL and code not printed:\n%s", out.String())
	}
	if strings.Contains(out.String(), fakeKey) {
		t.Errorf("the API key was printed:\n%s", out.String())
	}
	if polls.Load() != 1 {
		t.Errorf("polls = %d, want 1", polls.Load())
	}
}

func TestRunDeviceFlow_PendingThenSuccess(t *testing.T) {
	srv, polls := deviceServer(t, [][2]any{{400, pollPending}, {400, pollSlow}, {400, pollPending}, {200, pollOK}})
	var slept []time.Duration
	res, err := RunDeviceFlow(context.Background(), flowOpts(srv, nil, &slept))
	if err != nil {
		t.Fatalf("RunDeviceFlow: %v", err)
	}
	if res.APIKey != fakeKey {
		t.Errorf("key = %q", res.APIKey)
	}
	if polls.Load() != 4 {
		t.Errorf("polls = %d, want 4", polls.Load())
	}
	// The server's interval is used, and slow_down adds a second.
	wantSleeps := []time.Duration{5 * time.Second, 5 * time.Second, 6 * time.Second, 6 * time.Second}
	if len(slept) != len(wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", slept, wantSleeps)
	}
	for i := range slept {
		if slept[i] != wantSleeps[i] {
			t.Errorf("sleeps = %v, want %v", slept, wantSleeps)
			break
		}
	}
}

func TestRunDeviceFlow_Denied(t *testing.T) {
	srv, polls := deviceServer(t, [][2]any{{400, pollPending}, {400, pollDenied}})
	_, err := RunDeviceFlow(context.Background(), flowOpts(srv, nil, nil))
	if !errors.Is(err, ErrDeviceDenied) {
		t.Fatalf("err = %v, want ErrDeviceDenied", err)
	}
	if polls.Load() != 2 {
		t.Errorf("polls = %d, want polling to stop at the denial", polls.Load())
	}
}

func TestRunDeviceFlow_Expired(t *testing.T) {
	t.Run("server says gone", func(t *testing.T) {
		srv, _ := deviceServer(t, [][2]any{{400, pollPending}, {410, pollExpired}})
		_, err := RunDeviceFlow(context.Background(), flowOpts(srv, nil, nil))
		if !errors.Is(err, ErrDeviceExpired) {
			t.Fatalf("err = %v, want ErrDeviceExpired", err)
		}
	})
	t.Run("local deadline passes", func(t *testing.T) {
		srv, polls := deviceServer(t, [][2]any{{400, pollPending}})
		now := time.Unix(1_700_000_000, 0)
		opts := flowOpts(srv, nil, nil)
		opts.Now = func() time.Time { return now }
		opts.Sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
		_, err := RunDeviceFlow(context.Background(), opts)
		if !errors.Is(err, ErrDeviceExpired) {
			t.Fatalf("err = %v, want ErrDeviceExpired", err)
		}
		// expires_in 600s at a 5s interval.
		if got := polls.Load(); got != 120 {
			t.Errorf("polls = %d, want 120 before the code's lifetime ran out", got)
		}
	})
}

func TestRunDeviceFlow_Cancelled(t *testing.T) {
	srv, _ := deviceServer(t, [][2]any{{400, pollPending}})
	ctx, cancel := context.WithCancel(context.Background())
	opts := flowOpts(srv, nil, nil)
	opts.Sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	if _, err := RunDeviceFlow(ctx, opts); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRunDeviceFlow_RejectsUnsafeVerificationURL(t *testing.T) {
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "/relative", ""} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "d", "user_code": "U", "verification_uri": bad, "expires_in": 600, "interval": 5})
		}))
		opened := false
		opts := flowOpts(srv, nil, nil)
		opts.OpenBrowser = func(string) error { opened = true; return nil }
		_, err := RunDeviceFlow(context.Background(), opts)
		srv.Close()
		if err == nil || opened {
			t.Errorf("verification URL %q: err = %v, browser opened = %v; want an error and no browser", bad, err, opened)
		}
	}
}

func TestRunDeviceFlow_ApprovedWithoutKeyIsAnError(t *testing.T) {
	srv, _ := deviceServer(t, [][2]any{{200, `{"key_prefix":"x","last4":"y"}`}})
	if _, err := RunDeviceFlow(context.Background(), flowOpts(srv, nil, nil)); err == nil {
		t.Fatal("a 200 poll with no api_key returned no error")
	}
}

func TestCloudBalance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/balance" || r.Header.Get("Authorization") != "Bearer "+fakeKey {
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, `{"balance_cents":1234,"balance_dollars":12.34}`)
	}))
	defer srv.Close()
	cents, err := CloudBalance(context.Background(), nil, srv.URL+"/v1/", fakeKey)
	if err != nil || cents != 1234 {
		t.Fatalf("CloudBalance = %d, %v; want 1234", cents, err)
	}
	if _, err := CloudBalance(context.Background(), nil, srv.URL+"/v1", "wrong"); err == nil {
		t.Error("a rejected key returned no error")
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

func TestSetEnvFileValue_CreatesFileWith0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := SetEnvFileValue(path, CloudAPIKeyEnv, fakeKey); err != nil {
		t.Fatalf("SetEnvFileValue: %v", err)
	}
	if m := mode(t, path); m != 0o600 {
		t.Errorf("mode = %o, want 600", m)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "GPUAI_CLOUD_API_KEY="+fakeKey+"\n" {
		t.Errorf("file = %q", got)
	}
}

func TestSetEnvFileValue_MergesAndTightensMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	before := "# gpuctl settings\n" +
		"GPUCTL_HOST_PORT=8085\n" +
		"# GPUAI_CLOUD_API_KEY=\n" +
		"GPUAI_CLOUD_API_KEY=old-value\n" +
		"VULTR_MAX_INSTANCES=3\n" +
		"export GPUAI_CLOUD_API_KEY = older-duplicate\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetEnvFileValue(path, CloudAPIKeyEnv, fakeKey); err != nil {
		t.Fatalf("SetEnvFileValue: %v", err)
	}
	want := "# gpuctl settings\n" +
		"GPUCTL_HOST_PORT=8085\n" +
		"# GPUAI_CLOUD_API_KEY=\n" +
		"GPUAI_CLOUD_API_KEY=" + fakeKey + "\n" +
		"VULTR_MAX_INSTANCES=3\n"
	got, _ := os.ReadFile(path)
	if string(got) != want {
		t.Errorf("file =\n%s\nwant\n%s", got, want)
	}
	// A world-readable file is tightened once it holds the key.
	if m := mode(t, path); m != 0o600 {
		t.Errorf("mode = %o, want 600", m)
	}
	// No temp file is left behind.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only the env file", len(entries))
	}

	// Appends when the key is absent, keeping the other lines.
	if err := SetEnvFileValue(path, "OTHER_SETTING", "1"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if string(got) != want+"OTHER_SETTING=1\n" {
		t.Errorf("append result =\n%s", got)
	}
}

func TestSetEnvFileValue_RejectsBadInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := SetEnvFileValue(path, "BAD NAME", "x"); err == nil {
		t.Error("a variable name with a space was accepted")
	}
	if err := SetEnvFileValue(path, "KEY", "line1\nINJECTED=1"); err == nil {
		t.Error("a multi-line value was accepted")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a rejected write created the file")
	}
}

// scopedServer imitates a server that issues restricted keys when supported
// is true, and one that ignores the request otherwise. It records the scopes
// the start request carried.
func scopedServer(t *testing.T, supported bool, startStatus int, pollBody string, requested *map[string]string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/device":
			var req struct {
				Scopes map[string]string `json:"scopes"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			*requested = req.Scopes
			if startStatus != http.StatusOK {
				w.WriteHeader(startStatus)
				return
			}
			resp := map[string]any{
				"device_code": "dev-code-1", "user_code": "ABCD-EFGH",
				"verification_uri_complete": srv.URL + "/cloud/auth/device?code=ABCD-EFGH",
				"expires_in":                600, "interval": 5,
			}
			if supported {
				resp["scopes"] = req.Scopes
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/v1/auth/device/poll":
			_, _ = io.WriteString(w, pollBody)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

const pollOKScoped = `{"api_key":"` + fakeKey + `","last4":"-key","scopes":{"instances":"write","ssh_keys":"write","billing":"read"}}`

func TestEngineScopes(t *testing.T) {
	want := map[string]string{"instances": "write", "ssh_keys": "write", "billing": "read"}
	if got := EngineScopes(); !sameScopes(got, want) {
		t.Errorf("EngineScopes() = %v, want %v", got, want)
	}
	if got := DescribeScopes(EngineScopes()); got != "billing: read, instances: write, ssh_keys: write" {
		t.Errorf("DescribeScopes = %q", got)
	}
}

func TestRunDeviceFlow_RestrictedKey(t *testing.T) {
	var requested map[string]string
	srv := scopedServer(t, true, 200, pollOKScoped, &requested)
	var out bytes.Buffer
	opts := flowOpts(srv, &out, nil)
	opts.Scopes = EngineScopes()
	res, err := RunDeviceFlow(context.Background(), opts)
	if err != nil {
		t.Fatalf("RunDeviceFlow: %v", err)
	}
	if !sameScopes(requested, EngineScopes()) {
		t.Errorf("start carried scopes %v", requested)
	}
	if !res.Restricted() || !sameScopes(res.Scopes, EngineScopes()) {
		t.Errorf("result scopes = %v", res.Scopes)
	}
	if !strings.Contains(out.String(), "billing: read, instances: write, ssh_keys: write") || strings.Contains(out.String(), "UNRESTRICTED") {
		t.Errorf("output:\n%s", out.String())
	}
}

// Without Scopes the start body carries none, as before.
func TestRunDeviceFlow_DefaultRequestCarriesNoScopes(t *testing.T) {
	var requested map[string]string
	srv := scopedServer(t, true, 200, pollOK, &requested)
	res, err := RunDeviceFlow(context.Background(), flowOpts(srv, io.Discard, nil))
	if err != nil {
		t.Fatalf("RunDeviceFlow: %v", err)
	}
	if requested != nil || res.Restricted() {
		t.Errorf("requested=%v restricted=%v", requested, res.Restricted())
	}
}

func TestRunDeviceFlow_RestrictedUnsupported(t *testing.T) {
	var requested map[string]string
	srv := scopedServer(t, false, 200, pollOK, &requested)
	var out bytes.Buffer
	opts := flowOpts(srv, &out, nil)
	opts.Scopes = EngineScopes()
	if _, err := RunDeviceFlow(context.Background(), opts); !errors.Is(err, ErrRestrictedUnsupported) {
		t.Fatalf("err = %v, want ErrRestrictedUnsupported", err)
	}
	if strings.Contains(out.String(), "ABCD-EFGH") {
		t.Errorf("the code was shown although the login was refused:\n%s", out.String())
	}

	// Opting in continues, with a warning, and reports an unrestricted key.
	out.Reset()
	opts.AllowUnrestricted = true
	res, err := RunDeviceFlow(context.Background(), opts)
	if err != nil {
		t.Fatalf("RunDeviceFlow with AllowUnrestricted: %v", err)
	}
	if res.Restricted() {
		t.Error("an unrestricted key was reported as restricted")
	}
	if !strings.Contains(out.String(), "UNRESTRICTED") {
		t.Errorf("no warning:\n%s", out.String())
	}
}

func TestRunDeviceFlow_RestrictedMismatch(t *testing.T) {
	var requested map[string]string
	// The server acknowledged the restriction, then returned a default key.
	srv := scopedServer(t, true, 200, pollOK, &requested)
	opts := flowOpts(srv, io.Discard, nil)
	opts.Scopes = EngineScopes()
	opts.AllowUnrestricted = true
	if _, err := RunDeviceFlow(context.Background(), opts); !errors.Is(err, ErrRestrictedMismatch) {
		t.Fatalf("err = %v, want ErrRestrictedMismatch", err)
	}
}

func TestRunDeviceFlow_RestrictedRefused(t *testing.T) {
	var requested map[string]string
	srv := scopedServer(t, true, 400, "", &requested)
	opts := flowOpts(srv, io.Discard, nil)
	opts.Scopes = EngineScopes()
	_, err := RunDeviceFlow(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "refused the requested access") {
		t.Fatalf("err = %v", err)
	}
}
