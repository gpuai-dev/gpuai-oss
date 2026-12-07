package cliauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"
)

// DefaultCloudLoginBase is the GPU.ai site that serves the device
// authorization endpoints and the approval page.
const DefaultCloudLoginBase = "https://gpu.ai"

// Errors a device flow can end with.
var (
	// ErrDeviceDenied means the request was declined in the browser.
	ErrDeviceDenied = errors.New("the login was denied in the browser")
	// ErrDeviceExpired means the code expired before it was approved.
	ErrDeviceExpired = errors.New("the login code expired before it was approved")
	// ErrRestrictedUnsupported means the server did not acknowledge the
	// requested scopes, so approving would mint an unrestricted key. Nothing
	// has been approved or minted when it is returned.
	ErrRestrictedUnsupported = errors.New("the server does not issue restricted keys for this login")
	// ErrRestrictedMismatch means a key was minted, but its scopes are not
	// the ones that were requested. The key must not be stored.
	ErrRestrictedMismatch = errors.New("the server issued a key whose access differs from what was requested")
)

// Scope levels of a restricted key.
const (
	ScopeRead  = "read"
	ScopeWrite = "write"
)

// EngineScopes is the access a self-hosted gpuctl needs on a GPU.ai account
// to use it as a supplier, and nothing more: create, read and terminate
// instances, register the SSH keys those instances get, and read the
// balance. The catalog is public and needs no scope. A key with these scopes
// cannot add funds, charge a card, manage API keys or members, create
// auto-launch rules, or use inference.
func EngineScopes() map[string]string {
	return map[string]string{
		"instances": ScopeWrite,
		"ssh_keys":  ScopeWrite,
		"billing":   ScopeRead,
	}
}

// DescribeScopes renders a scope map as a stable, readable list such as
// "billing: read, instances: write, ssh_keys: write".
func DescribeScopes(scopes map[string]string) string {
	names := make([]string, 0, len(scopes))
	for name := range scopes {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+": "+scopes[name])
	}
	return strings.Join(parts, ", ")
}

func sameScopes(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// DeviceFlowOpts configures RunDeviceFlow. Zero values get defaults.
type DeviceFlowOpts struct {
	// LoginBaseURL is the site serving /api/v1/auth/device (default
	// DefaultCloudLoginBase).
	LoginBaseURL string
	// OpenBrowser opens the verification URL, when set and not disabled by
	// GPU_BROWSER_DISABLED. The URL and code are always printed too.
	OpenBrowser func(url string) error
	// Out receives the instructions (default: discarded).
	Out io.Writer
	// Scopes asks the server for a restricted key carrying exactly these
	// per-resource levels (see EngineScopes). The server shows them on the
	// approval page and can only narrow what the approving user's role
	// allows. Nil asks for the server's default key.
	Scopes map[string]string
	// AllowUnrestricted continues when the server does not acknowledge
	// Scopes, which means it will mint its default, unrestricted key. Without
	// it RunDeviceFlow stops with ErrRestrictedUnsupported before anything is
	// approved.
	AllowUnrestricted bool
	// HTTPClient, Sleep and Now are test seams.
	HTTPClient *http.Client
	Sleep      func(context.Context, time.Duration) error
	Now        func() time.Time
}

// DeviceFlowResult is a completed device flow. APIKey is a secret: callers
// store it and never print it. Last4 is safe to show.
type DeviceFlowResult struct {
	APIKey string
	Last4  string
	// Scopes is the access the server reports for the key. Nil means the
	// server reported none, which is its default, unrestricted key.
	Scopes map[string]string
}

// Restricted reports whether the server confirmed a restricted key.
func (r *DeviceFlowResult) Restricted() bool { return len(r.Scopes) > 0 }

type deviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	// Scopes echoes an accepted restricted request. A server that does not
	// know restricted requests ignores the field and omits the echo.
	Scopes map[string]string `json:"scopes"`
}

// RunDeviceFlow runs GPU.ai's device authorization flow, the same one the
// hosted `gpu login` uses (modelled on RFC 8628):
//
//	POST {base}/api/v1/auth/device       -> device_code, user_code, verification_uri(_complete), expires_in, interval
//	     body {"scopes": {...}} (optional) -> the same, plus "scopes" echoed when the restriction is accepted
//	POST {base}/api/v1/auth/device/poll  -> 200 {api_key, key_prefix, last4, scopes (restricted keys only)}
//	                                        400 {code: authorization_pending | slow_down | access_denied}
//	                                        410 {code: expired_token}
//
// The user approves in a browser, signing up first if they have no account.
// The key is returned exactly once by the server.
//
// With opts.Scopes the flow asks for a restricted key. The start response
// must echo the scopes: a server that predates restricted requests ignores
// them and would mint its default key, so without the echo the flow stops
// before the user is asked to approve anything, unless AllowUnrestricted is
// set. The key that comes back is checked against the request as well.
func RunDeviceFlow(ctx context.Context, opts DeviceFlowOpts) (*DeviceFlowResult, error) {
	base := strings.TrimRight(opts.LoginBaseURL, "/")
	if base == "" {
		base = DefaultCloudLoginBase
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	startBody := map[string]any{}
	if len(opts.Scopes) > 0 {
		startBody["scopes"] = opts.Scopes
	}
	status, body, err := postJSON(ctx, hc, base+"/api/v1/auth/device", startBody)
	if err != nil {
		return nil, fmt.Errorf("start login: %w", err)
	}
	if status == http.StatusBadRequest && len(opts.Scopes) > 0 {
		return nil, fmt.Errorf("start login: the server refused the requested access (%s)", DescribeScopes(opts.Scopes))
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("start login: HTTP %d", status)
	}
	var start deviceStart
	if err := json.Unmarshal(body, &start); err != nil || start.DeviceCode == "" {
		return nil, errors.New("start login: unexpected response")
	}
	restricted := false
	if len(opts.Scopes) > 0 {
		switch {
		case sameScopes(start.Scopes, opts.Scopes):
			restricted = true
		case len(start.Scopes) > 0:
			// The server acknowledged a restriction, but a different one.
			return nil, ErrRestrictedMismatch
		case !opts.AllowUnrestricted:
			return nil, ErrRestrictedUnsupported
		}
	}

	// Prefer the complete URI: it carries the code, so one click is enough.
	visitURL := start.VerificationURIComplete
	if visitURL == "" {
		visitURL = start.VerificationURI
	}
	if !safeBrowserURL(visitURL) {
		return nil, errors.New("start login: the server returned an unusable verification URL")
	}
	fmt.Fprintf(out, "\nTo connect your GPU.ai account, open:\n\n  %s\n\nand confirm this code: %s\n\n", visitURL, start.UserCode)
	if restricted {
		fmt.Fprintf(out, "The approval page lists the access this key gets (%s). It gets nothing else.\n", DescribeScopes(opts.Scopes))
	} else if len(opts.Scopes) > 0 {
		fmt.Fprintln(out, "WARNING: this server does not issue restricted keys for this login. Approving creates an\n"+
			"UNRESTRICTED key with the full API access of your account role, not only the access gpuctl needs.")
	}
	if opts.OpenBrowser != nil {
		if err := opts.OpenBrowser(visitURL); err != nil {
			fmt.Fprintf(out, "Could not open a browser (%v). Open the URL above yourself.\n", err)
		} else {
			fmt.Fprintln(out, "A browser window should have opened. Waiting for approval...")
		}
	} else {
		fmt.Fprintln(out, "Waiting for approval...")
	}

	expires := time.Duration(start.ExpiresIn) * time.Second
	if expires <= 0 {
		expires = 10 * time.Minute
	}
	deadline := now().Add(expires)
	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for now().Before(deadline) {
		if err := sleep(ctx, interval); err != nil {
			return nil, err
		}
		status, body, err := postJSON(ctx, hc, base+"/api/v1/auth/device/poll",
			map[string]string{"device_code": start.DeviceCode})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue // a dropped poll is retried until the code expires
		}
		switch status {
		case http.StatusOK:
			var ok struct {
				APIKey string            `json:"api_key"`
				Last4  string            `json:"last4"`
				Scopes map[string]string `json:"scopes"`
			}
			if err := json.Unmarshal(body, &ok); err != nil || strings.TrimSpace(ok.APIKey) == "" {
				return nil, errors.New("login approved, but the server returned no API key")
			}
			if restricted && !sameScopes(ok.Scopes, opts.Scopes) {
				// A key exists, but it is not the one that was asked for. It
				// is dropped here, never stored.
				return nil, ErrRestrictedMismatch
			}
			return &DeviceFlowResult{APIKey: strings.TrimSpace(ok.APIKey), Last4: ok.Last4, Scopes: ok.Scopes}, nil
		case http.StatusBadRequest:
			var pending struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(body, &pending)
			switch pending.Code {
			case "access_denied":
				return nil, ErrDeviceDenied
			case "expired_token":
				return nil, ErrDeviceExpired
			case "slow_down":
				interval += time.Second
			}
			// authorization_pending: keep polling.
		case http.StatusGone:
			return nil, ErrDeviceExpired
		case http.StatusTooManyRequests:
			interval += time.Second
		default:
			if status >= 500 {
				continue
			}
			return nil, fmt.Errorf("login failed: HTTP %d", status)
		}
	}
	return nil, ErrDeviceExpired
}

// safeBrowserURL accepts only absolute http(s) URLs, so a server response
// can never make the CLI hand a file path or another scheme to the OS opener.
func safeBrowserURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// OpenBrowser opens url with the platform's default handler.
func OpenBrowser(url string) error {
	if !safeBrowserURL(url) {
		return errors.New("not an http(s) URL")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	}
	return fmt.Errorf("unsupported platform %s", runtime.GOOS)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// postJSON posts a JSON body and returns the status and the response body.
func postJSON(ctx context.Context, hc *http.Client, url string, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// CloudBalance reads the balance of the GPU.ai account an API key belongs to
// (GET {apiBase}/billing/balance), in US cents. It is best effort: a key
// without the billing:read scope, or any other failure, returns an error the
// caller can ignore.
func CloudBalance(ctx context.Context, hc *http.Client, apiBase, apiKey string) (int64, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/billing/balance", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, errors.New("balance request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("balance: HTTP %d", resp.StatusCode)
	}
	var b struct {
		BalanceCents *int64 `json:"balance_cents"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&b); err != nil || b.BalanceCents == nil {
		return 0, errors.New("balance: unexpected response")
	}
	return *b.BalanceCents, nil
}
