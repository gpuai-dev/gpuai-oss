package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/cliauth"
)

// fakeCloudKey is a made-up credential, deliberately not shaped like a real
// key.
const fakeCloudKey = "fake-cloud-key-for-cli-tests"

// engineScopesJSON is the restricted access `gpu login --cloud` asks for, as
// the server echoes it.
const engineScopesJSON = `{"billing":"read","instances":"write","ssh_keys":"write"}`

// fakeCloud serves the device flow and the balance endpoint of a server that
// issues restricted keys: it echoes the requested scopes on start. pollStatus
// and pollBody are the single poll answer.
func fakeCloud(t *testing.T, pollStatus int, pollBody string, balanceStatus int) *httptest.Server {
	return fakeCloudServer(t, true, pollStatus, pollBody, balanceStatus, nil)
}

// fakeCloudServer is fakeCloud with a choice of whether the server knows
// restricted requests. A server that does not ignores the scopes, as the
// real one did before it learned them. polls, when set, counts poll calls.
func fakeCloudServer(t *testing.T, scoped bool, pollStatus int, pollBody string, balanceStatus int, polls *int) *httptest.Server {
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
			if got, _ := json.Marshal(req.Scopes); string(got) != engineScopesJSON {
				t.Errorf("start requested scopes %s, want %s", got, engineScopesJSON)
			}
			resp := map[string]any{
				"device_code": "dc", "user_code": "WXYZ-2345",
				"verification_uri_complete": srv.URL + "/cloud/auth/device?code=WXYZ-2345",
				"expires_in":                600, "interval": 0,
			}
			if scoped {
				resp["scopes"] = req.Scopes
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/v1/auth/device/poll":
			if polls != nil {
				*polls++
			}
			w.WriteHeader(pollStatus)
			_, _ = io.WriteString(w, pollBody)
		case "/v1/billing/balance":
			if r.Header.Get("Authorization") != "Bearer "+fakeCloudKey {
				t.Errorf("balance Authorization = %q", r.Header.Get("Authorization"))
			}
			if balanceStatus != 200 {
				w.WriteHeader(balanceStatus)
				return
			}
			_, _ = io.WriteString(w, `{"balance_cents":500}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// runCloudLoginCmd runs `gpu login --cloud` against srv with the browser
// stubbed out. It returns the combined output and the URL the browser stub
// was asked to open.
func runCloudLoginCmd(t *testing.T, srv *httptest.Server, extra ...string) (string, string, error) {
	t.Helper()
	var opened string
	prevOpen, prevSleep := openBrowserFn, cloudLoginSleep
	openBrowserFn = func(u string) error { opened = u; return nil }
	cloudLoginSleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { openBrowserFn, cloudLoginSleep = prevOpen, prevSleep })
	t.Setenv("GPU_BROWSER_DISABLED", "")

	root := newRootCmd()
	args := append([]string{"login", "--cloud", "--login-base", srv.URL, "--cloud-api-base", srv.URL + "/v1"}, extra...)
	root.SetArgs(args)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	err := root.Execute()
	return buf.String(), opened, err
}

func TestLoginCloud_StoresKeyInEnvFile(t *testing.T) {
	srv := fakeCloud(t, 200, `{"api_key":"`+fakeCloudKey+`","key_prefix":"fake","last4":"ests","scopes":`+engineScopesJSON+`}`, 200)
	dir := t.TempDir()
	envFile := filepath.Join(dir, "gpuctl.env")
	if err := os.WriteFile(envFile, []byte("GPUCTL_HOST_PORT=8085\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	out, opened, err := runCloudLoginCmd(t, srv, "--env-file", envFile)
	if err != nil {
		t.Fatalf("login --cloud: %v\n%s", err, out)
	}
	got, _ := os.ReadFile(envFile)
	if string(got) != "GPUCTL_HOST_PORT=8085\nGPUAI_CLOUD_API_KEY="+fakeCloudKey+"\n" {
		t.Errorf("env file = %q", got)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(envFile)
		if st.Mode().Perm() != 0o600 {
			t.Errorf("env file mode = %o, want 600", st.Mode().Perm())
		}
	}
	if strings.Contains(out, fakeCloudKey) {
		t.Errorf("the key was echoed:\n%s", out)
	}
	for _, want := range []string{"WXYZ-2345", srv.URL + "/cloud/auth/device?code=WXYZ-2345", "ending in ests",
		"GPU.ai balance: $5.00", "charged to your GPU.ai balance",
		"Key access: restricted (billing: read, instances: write, ssh_keys: write)", "docker compose -f deploy/docker-compose.yml up -d"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if opened != srv.URL+"/cloud/auth/device?code=WXYZ-2345" {
		t.Errorf("browser opened %q", opened)
	}
	if strings.Contains(out, "UNRESTRICTED") {
		t.Errorf("a restricted key was reported as unrestricted:\n%s", out)
	}
	// The CLI's own credentials for the local gpuctl are not touched.
	if _, err := os.Stat(cliauth.CredentialsPath()); err == nil {
		t.Error("login --cloud wrote the CLI credentials file")
	}
}

func TestLoginCloud_NoBrowserAndNoBalance(t *testing.T) {
	srv := fakeCloud(t, 200, `{"api_key":"`+fakeCloudKey+`","last4":"ests","scopes":`+engineScopesJSON+`}`, 403)
	envFile := filepath.Join(t.TempDir(), "new.env")
	out, opened, err := runCloudLoginCmd(t, srv, "--env-file", envFile, "--no-browser")
	if err != nil {
		t.Fatalf("login --cloud: %v\n%s", err, out)
	}
	if opened != "" {
		t.Errorf("--no-browser opened %q", opened)
	}
	// A key that cannot read billing still logs in. No balance line and no
	// promised amount.
	if strings.Contains(out, "balance: $") {
		t.Errorf("a balance was printed without one from the API:\n%s", out)
	}
	if got, _ := os.ReadFile(envFile); string(got) != "GPUAI_CLOUD_API_KEY="+fakeCloudKey+"\n" {
		t.Errorf("env file = %q", got)
	}
}

func TestLoginCloud_DeniedWritesNothing(t *testing.T) {
	srv := fakeCloud(t, 400, `{"code":"access_denied"}`, 200)
	envFile := filepath.Join(t.TempDir(), "gpuctl.env")
	out, _, err := runCloudLoginCmd(t, srv, "--env-file", envFile)
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err = %v, want a denial\n%s", err, out)
	}
	if _, statErr := os.Stat(envFile); statErr == nil {
		t.Error("a denied login created the env file")
	}
}

func TestLoginCloud_ChecksDestinationBeforeLogin(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()

	// Default --env-file outside a checkout: refuse before any request, so a
	// key is never minted that cannot be stored.
	t.Chdir(t.TempDir())
	out, _, err := runCloudLoginCmd(t, srv)
	if err == nil || !strings.Contains(err.Error(), "--env-file") {
		t.Fatalf("err = %v, want a hint to pass --env-file\n%s", err, out)
	}
	// An explicit path in a directory that does not exist.
	_, _, err = runCloudLoginCmd(t, srv, "--env-file", filepath.Join(t.TempDir(), "missing", ".env"))
	if err == nil {
		t.Fatal("a missing directory was accepted")
	}
	// --cloud does not take a pasted key.
	_, _, err = runCloudLoginCmd(t, srv, "--api-key", "x")
	if err == nil {
		t.Fatal("--cloud with --api-key was accepted")
	}
	if hits != 0 {
		t.Errorf("%d requests were made before the destination check passed", hits)
	}
}

// A server that does not know restricted requests would mint its default,
// unrestricted key. The command stops before the user is asked to approve.
func TestLoginCloud_ServerWithoutRestrictedKeysStops(t *testing.T) {
	polls := 0
	srv := fakeCloudServer(t, false, 200, `{"api_key":"`+fakeCloudKey+`","last4":"ests"}`, 200, &polls)
	envFile := filepath.Join(t.TempDir(), "gpuctl.env")
	out, opened, err := runCloudLoginCmd(t, srv, "--env-file", envFile)
	if err == nil {
		t.Fatalf("an unrestricted key was accepted without --allow-full-access\n%s", out)
	}
	for _, want := range []string{"--allow-full-access", "Nothing was approved", "billing: read, instances: write, ssh_keys: write"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if polls != 0 || opened != "" {
		t.Errorf("the flow went on after the refusal: polls=%d opened=%q", polls, opened)
	}
	if strings.Contains(out, "WXYZ-2345") {
		t.Errorf("the approval code was shown for a login that was refused:\n%s", out)
	}
	if _, statErr := os.Stat(envFile); statErr == nil {
		t.Error("the env file was created")
	}
}

// With --allow-full-access the default key is stored, and the output says
// so before the approval and again after it.
func TestLoginCloud_AllowFullAccessSaysWhatItStored(t *testing.T) {
	srv := fakeCloudServer(t, false, 200, `{"api_key":"`+fakeCloudKey+`","last4":"ests"}`, 200, nil)
	envFile := filepath.Join(t.TempDir(), "gpuctl.env")
	out, _, err := runCloudLoginCmd(t, srv, "--env-file", envFile, "--allow-full-access")
	if err != nil {
		t.Fatalf("login --cloud --allow-full-access: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(envFile); string(got) != "GPUAI_CLOUD_API_KEY="+fakeCloudKey+"\n" {
		t.Errorf("env file = %q", got)
	}
	if n := strings.Count(out, "UNRESTRICTED"); n != 2 {
		t.Errorf("UNRESTRICTED appears %d times, want it before approval and after:\n%s", n, out)
	}
	if before, after := strings.Index(out, "UNRESTRICTED"), strings.Index(out, "Waiting for approval"); before < 0 || after < 0 || before > after {
		t.Errorf("the warning must come before the wait for approval:\n%s", out)
	}
	if strings.Contains(out, "Key access: restricted") {
		t.Errorf("an unrestricted key was reported as restricted:\n%s", out)
	}
}

// The server accepted the restriction, then returned a key without it. The
// key is dropped, never stored.
func TestLoginCloud_KeyWithoutTheRequestedScopesIsNotStored(t *testing.T) {
	for name, pollBody := range map[string]string{
		"no scopes":     `{"api_key":"` + fakeCloudKey + `","last4":"ests"}`,
		"wider scopes":  `{"api_key":"` + fakeCloudKey + `","last4":"ests","scopes":{"billing":"write","instances":"write","ssh_keys":"write"}}`,
		"extra scope":   `{"api_key":"` + fakeCloudKey + `","last4":"ests","scopes":{"billing":"read","instances":"write","ssh_keys":"write","webhooks":"write"}}`,
		"missing scope": `{"api_key":"` + fakeCloudKey + `","last4":"ests","scopes":{"instances":"write"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := fakeCloud(t, 200, pollBody, 200)
			envFile := filepath.Join(t.TempDir(), "gpuctl.env")
			// --allow-full-access must not excuse a mismatch either.
			out, _, err := runCloudLoginCmd(t, srv, "--env-file", envFile, "--allow-full-access")
			if err == nil || !strings.Contains(err.Error(), "revoke") {
				t.Fatalf("err = %v, want a refusal that says to revoke the key\n%s", err, out)
			}
			if _, statErr := os.Stat(envFile); statErr == nil {
				t.Error("the mismatched key was stored")
			}
			if strings.Contains(out+err.Error(), fakeCloudKey) {
				t.Error("the key was echoed")
			}
		})
	}
}
