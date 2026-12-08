// Package gpuai implements the Provider interface for GPU.ai's hosted
// platform, through its public developer API (https://api.gpu.ai/v1).
//
// The adapter is built into gpuctl but inert until GPUAI_CLOUD_API_KEY is set: with
// no key it advertises nothing and makes no network calls. With a key, every
// launch placed on it rents a real machine and is charged to the GPU.ai
// account the key belongs to.
//
// Mental model: "our own API, one level up." The hosted API has the same
// shapes gpuctl serves (GET /pricing, POST /instances, GET /operations/{id},
// GET and DELETE /instances/{id}), so the mapping is mostly one to one. The
// differences that need code are that a create is asynchronous (it returns an
// operation whose instance id appears later), that SSH keys are registered
// objects passed by id, and that the SSH endpoint is a hostname and port
// rather than an IP address.
package gpuai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// DefaultBaseURL is the hosted public API.
const DefaultBaseURL = "https://api.gpu.ai/v1"

const maxRetryAttempts = 3

// Per-operation default timeouts, applied only when the caller's context has
// no deadline. listTimeout matches the availability poller's probe budget.
const (
	listTimeout      = 10 * time.Second
	provisionTimeout = 90 * time.Second
	statusTimeout    = 10 * time.Second
	terminateTimeout = 30 * time.Second
)

// maxRetryAfter caps how long one 429 may park a call. The caller's context
// still bounds the total.
const maxRetryAfter = 30 * time.Second

// Client is an HTTP client for the hosted public API.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	logger     *slog.Logger
	// backoff is the base delay between retries of a 5xx or network error.
	backoff time.Duration
}

// ClientOption configures the client.
type ClientOption func(*Client)

// WithBaseURL overrides the API endpoint. It is the httptest seam and the
// GPUAI_CLOUD_API_BASE override.
func WithBaseURL(u string) ClientOption {
	return func(c *Client) {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			c.baseURL = u
		}
	}
}

// WithHTTPClient overrides the HTTP client.
func WithHTTPClient(hc *http.Client) ClientOption { return func(c *Client) { c.httpClient = hc } }

// WithLogger overrides the logger.
func WithLogger(l *slog.Logger) ClientOption {
	return func(c *Client) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithRetryBackoff overrides the base retry delay (tests).
func WithRetryBackoff(d time.Duration) ClientOption { return func(c *Client) { c.backoff = d } }

// NewClient creates a client. Auth is `Authorization: Bearer <key>`.
func NewClient(apiKey string, opts ...ClientOption) *Client {
	c := &Client{
		apiKey:     strings.TrimSpace(apiKey),
		baseURL:    DefaultBaseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		logger:     slog.Default(),
		backoff:    time.Second,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// apiError is a non-2xx answer. Error() carries only the status and the
// hosted API's stable machine code: a launch failure's error string can reach
// API callers through the operation detail, so the free-text body stays in
// the operator log.
type apiError struct {
	StatusCode int
	Code       string
	// CurrentPrice and MaxPrice are set on price_changed.
	CurrentPrice float64
	MaxPrice     float64
}

func (e *apiError) Error() string {
	if e.StatusCode == 0 {
		return fmt.Sprintf("operation failed (%s)", e.Code)
	}
	if e.Code != "" {
		return fmt.Sprintf("HTTP %d (%s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

// problem is the RFC 7807 body the hosted API answers errors with.
type problem struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// redact removes the API key from text bound for a log line.
func (c *Client) redact(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "[redacted]")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// do issues one request and unmarshals a 2xx JSON body into result. It
// returns the response so the retry loop can read the status and headers.
func (c *Client) do(ctx context.Context, method, path string, body, result any, headers map[string]string) (*http.Response, error) {
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gpuai-oss-gpuctl")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// A transport error can quote the URL, never a header.
		return nil, fmt.Errorf("execute request: %s", c.redact(err.Error()))
	}
	defer resp.Body.Close()

	respBody, err := provider.ReadResponseBody(resp.Body, provider.MaxResponseBytes)
	if err != nil {
		return resp, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		var p problem
		_ = json.Unmarshal(respBody, &p)
		// A 404 is routine (an instance that is already gone), so it logs
		// at debug. The body is for the operator only.
		level := slog.LevelWarn
		if resp.StatusCode == http.StatusNotFound {
			level = slog.LevelDebug
		}
		c.logger.Log(ctx, level, "gpuai API error response",
			"method", method, "path", path, "status", resp.StatusCode, "code", p.Code,
			"body", c.redact(truncate(string(respBody), 300)))
		return resp, &apiError{StatusCode: resp.StatusCode, Code: p.Code}
	}

	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return resp, fmt.Errorf("unmarshal response: %w", err)
		}
	}
	return resp, nil
}

// doWithRetry retries transient failures: three attempts, Retry-After
// honored on 429 (capped), backoff on 5xx and network errors, no retry on any
// other 4xx. A POST is only safe here because every create carries an
// Idempotency-Key.
func (c *Client) doWithRetry(ctx context.Context, op, method, path string, body, result any, headers map[string]string) error {
	var lastErr error
	for attempt := 0; attempt < maxRetryAttempts; attempt++ {
		resp, err := c.do(ctx, method, path, body, result, headers)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		delay := c.backoff << uint(attempt)
		if resp != nil {
			switch {
			case resp.StatusCode == http.StatusTooManyRequests:
				delay = parseRetryAfter(resp.Header.Get("Retry-After"))
			case resp.StatusCode >= 400 && resp.StatusCode < 500:
				return err
			}
		}
		if attempt == maxRetryAttempts-1 {
			break
		}
		c.logger.Warn("gpuai API call failed, retrying",
			"op", op, "attempt", attempt+1, "delay", delay, "error", err.Error())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return fmt.Errorf("%s failed after %d attempts: %w", op, maxRetryAttempts, lastErr)
}

// parseRetryAfter reads a Retry-After header in seconds, defaulting to 5s and
// capping at maxRetryAfter.
func parseRetryAfter(val string) time.Duration {
	d := 5 * time.Second
	if s, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && s >= 0 {
		d = time.Duration(s) * time.Second
	}
	if d > maxRetryAfter {
		d = maxRetryAfter
	}
	return d
}

// contextWithDefaultTimeout applies a default timeout only when the caller's
// context has no deadline yet.
func contextWithDefaultTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// mapError turns a hosted API error into the engine's error kinds. Anything
// unrecognised is returned unchanged.
func mapError(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.Code {
	case "insufficient_balance":
		// The GPU.ai account is out of credit. Every launch fails the same
		// way until it is topped up, so the engine suspends the adapter.
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrAccountUnfunded)
	case "quota_exceeded", "region_not_supported", "dedicated_ip_limit":
		// An account-side limit a retry cannot lift.
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrQuotaExceeded)
	case "price_changed":
		if ae.CurrentPrice > 0 {
			return &provider.CostCeilingError{CheapestCostPerHour: ae.CurrentPrice, CeilingCostPerHour: ae.MaxPrice}
		}
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrCostCeilingExceeded)
	case "offering_unavailable", "operation_failed", "disk_unavailable", "disk_exceeds_offering":
		// Stock moved between the poll and the launch. The engine tries the
		// next candidate.
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrNoCapacity)
	case "invalid_gpu_type", "gpu_vram_too_small", "model_too_large":
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrInvalidGPUType)
	case "unauthenticated", "invalid_api_key", "insufficient_scope":
		return fmt.Errorf("%s: API key rejected: %w", ae.Error(), provider.ErrProviderUnavailable)
	}
	switch ae.StatusCode {
	case http.StatusPaymentRequired:
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrAccountUnfunded)
	case http.StatusUnauthorized:
		return fmt.Errorf("%s: API key rejected: %w", ae.Error(), provider.ErrProviderUnavailable)
	}
	if ae.StatusCode >= 500 || ae.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("%s: %w", ae.Error(), provider.ErrProviderUnavailable)
	}
	return err
}

// isStatus reports whether err is an API error with the given HTTP status.
func isStatus(err error, status int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.StatusCode == status
}

// --- Typed API surface ---------------------------------------------------

// pricingRow is one row of GET /pricing.
type pricingRow struct {
	GPUType        string  `json:"gpu_type"`
	GPUCount       int     `json:"gpu_count"`
	CPUCores       int     `json:"cpu_cores"`
	RAMGB          int     `json:"ram_gb"`
	StorageGB      int     `json:"storage_gb"`
	Region         string  `json:"region"`
	Tier           string  `json:"tier"`
	PricePerHour   float64 `json:"price_per_hour"`
	Available      int     `json:"available"`
	InstantBoot    bool    `json:"instant_boot"`
	InstanceDiskGB int     `json:"instance_disk_gb"`
	CapacityClass  string  `json:"capacity_class"`
	OfferingID     string  `json:"offering_id"`
}

type pricingPage struct {
	Data       []pricingRow `json:"data"`
	NextCursor *string      `json:"next_cursor"`
}

// maxPages bounds every cursor-follow loop against a non-advancing cursor.
const maxPages = 25

func (c *Client) listPricing(ctx context.Context) ([]pricingRow, error) {
	var all []pricingRow
	cursor := ""
	for page := 0; page < maxPages; page++ {
		path := "/pricing?limit=200"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var p pricingPage
		if err := c.doWithRetry(ctx, "ListPricing", http.MethodGet, path, nil, &p, nil); err != nil {
			return nil, err
		}
		all = append(all, p.Data...)
		if p.NextCursor == nil || *p.NextCursor == "" {
			break
		}
		cursor = *p.NextCursor
	}
	return all, nil
}

// balance is the part of GET /billing/balance the adapter reads.
type balance struct {
	BalanceCents int64 `json:"balance_cents"`
}

func (c *Client) getBalance(ctx context.Context) (*balance, error) {
	var b balance
	if err := c.doWithRetry(ctx, "GetBalance", http.MethodGet, "/billing/balance", nil, &b, nil); err != nil {
		return nil, err
	}
	return &b, nil
}

type sshKey struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
}

type sshKeyPage struct {
	Data       []sshKey `json:"data"`
	NextCursor *string  `json:"next_cursor"`
}

func (c *Client) listSSHKeys(ctx context.Context) ([]sshKey, error) {
	var all []sshKey
	cursor := ""
	for page := 0; page < maxPages; page++ {
		path := "/ssh-keys?limit=200"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var p sshKeyPage
		if err := c.doWithRetry(ctx, "ListSSHKeys", http.MethodGet, path, nil, &p, nil); err != nil {
			return nil, err
		}
		all = append(all, p.Data...)
		if p.NextCursor == nil || *p.NextCursor == "" {
			break
		}
		cursor = *p.NextCursor
	}
	return all, nil
}

func (c *Client) createSSHKey(ctx context.Context, name, publicKey string) (*sshKey, error) {
	var k sshKey
	body := map[string]string{"name": name, "public_key": publicKey}
	if _, err := c.do(ctx, http.MethodPost, "/ssh-keys", body, &k, nil); err != nil {
		return nil, err
	}
	return &k, nil
}

type instancePort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Primary  bool   `json:"primary,omitempty"`
}

// createInstanceRequest is the POST /instances body.
type createInstanceRequest struct {
	GPUType         string            `json:"gpu_type"`
	GPUCount        int               `json:"gpu_count"`
	Region          string            `json:"region,omitempty"`
	Tier            string            `json:"tier"`
	SSHKeyIDs       []string          `json:"ssh_key_ids,omitempty"`
	Name            string            `json:"name,omitempty"`
	MaxPricePerHour *float64          `json:"max_price_per_hour,omitempty"`
	OfferingID      string            `json:"offering_id,omitempty"`
	Image           string            `json:"image,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	Ports           []instancePort    `json:"ports,omitempty"`
	// AutoTerminateHours is a runtime limit the hosted platform enforces on
	// its side, whatever happens to this server. Omitted for no limit.
	AutoTerminateHours int `json:"auto_terminate_hours,omitempty"`
}

type operationError struct {
	Code                string   `json:"code"`
	Detail              string   `json:"detail"`
	CurrentPricePerHour *float64 `json:"current_price_per_hour"`
	MaxPricePerHour     *float64 `json:"max_price_per_hour"`
}

// operation is the async handle a create or delete returns.
type operation struct {
	OperationID string          `json:"operation_id"`
	State       string          `json:"state"`
	ResourceID  *string         `json:"resource_id"`
	Error       *operationError `json:"error"`
}

func (c *Client) createInstance(ctx context.Context, req createInstanceRequest, idempotencyKey string) (*operation, error) {
	var op operation
	err := c.doWithRetry(ctx, "CreateInstance", http.MethodPost, "/instances", req, &op,
		map[string]string{"Idempotency-Key": idempotencyKey})
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (c *Client) getOperation(ctx context.Context, id string) (*operation, error) {
	var op operation
	if err := c.doWithRetry(ctx, "GetOperation", http.MethodGet, "/operations/"+url.PathEscape(id), nil, &op, nil); err != nil {
		return nil, err
	}
	return &op, nil
}

type connection struct {
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
}

// instance is the part of the hosted Instance the adapter reads.
type instance struct {
	ID           string      `json:"id"`
	Name         *string     `json:"name"`
	Status       string      `json:"status"`
	Region       string      `json:"region"`
	PricePerHour float64     `json:"price_per_hour"`
	Connection   *connection `json:"connection"`
	BootPhase    string      `json:"boot_phase"`
	CreatedAt    *time.Time  `json:"created_at"`
}

type instancePage struct {
	Data       []instance `json:"data"`
	NextCursor *string    `json:"next_cursor"`
}

func (c *Client) getInstance(ctx context.Context, id string) (*instance, error) {
	var inst instance
	if err := c.doWithRetry(ctx, "GetInstance", http.MethodGet, "/instances/"+url.PathEscape(id), nil, &inst, nil); err != nil {
		return nil, err
	}
	return &inst, nil
}

func (c *Client) deleteInstance(ctx context.Context, id string) error {
	return c.doWithRetry(ctx, "DeleteInstance", http.MethodDelete, "/instances/"+url.PathEscape(id), nil, nil, nil)
}

// listInstances returns the account's non-terminated instances.
func (c *Client) listInstances(ctx context.Context) ([]instance, error) {
	var all []instance
	cursor := ""
	for page := 0; page < maxPages; page++ {
		path := "/instances?limit=200"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var p instancePage
		if err := c.doWithRetry(ctx, "ListInstances", http.MethodGet, path, nil, &p, nil); err != nil {
			return nil, err
		}
		all = append(all, p.Data...)
		if p.NextCursor == nil || *p.NextCursor == "" {
			break
		}
		cursor = *p.NextCursor
	}
	return all, nil
}
