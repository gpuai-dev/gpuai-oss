package gpuai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/instanceid"
	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// Compile-time checks.
var (
	_ provider.Provider            = (*Adapter)(nil)
	_ provider.ProvisionCapability = (*Adapter)(nil)
)

// opRefPrefix marks an upstream id that is a hosted operation id rather than
// an instance id. Provision returns one when the hosted create was accepted
// but had not attached its instance before the call's deadline. GetStatus and
// Terminate resolve it, so an accepted create is never dropped untracked.
const opRefPrefix = "op:"

// errNotConfigured is returned by lifecycle calls on an adapter with no key.
var errNotConfigured = fmt.Errorf("supplier is not configured: %w", provider.ErrProviderUnavailable)

// Adapter implements provider.Provider on top of the hosted public API.
type Adapter struct {
	client *Client
	logger *slog.Logger

	// opPollInterval is the delay between reads of a create operation.
	opPollInterval time.Duration
	// resolve turns the hosted SSH hostname into an IP address.
	resolve func(ctx context.Context, host string) (string, error)
	// autoTerminateHours, when positive, is sent with every create as the
	// hosted runtime limit.
	autoTerminateHours int

	mu sync.Mutex
	// rows holds the last poll's pricing rows by hosted offering id, so a
	// launch can validate its pin and bound its price.
	rows map[string]pricingRow
	// keyIDs caches hosted SSH key ids by fingerprint.
	keyIDs map[string]string
}

// Option configures the adapter.
type Option func(*Adapter)

// WithOperationPollInterval overrides the create-operation poll delay (tests).
func WithOperationPollInterval(d time.Duration) Option {
	return func(a *Adapter) { a.opPollInterval = d }
}

// MaxAutoTerminateHours is the largest runtime limit the hosted API accepts.
const MaxAutoTerminateHours = 720

// WithAutoTerminateHours makes every launch carry a runtime limit that the
// hosted platform enforces itself: the machine is terminated, and billing
// stops, that many hours after it starts running, even if this server has
// lost its database or is gone. Zero or less sends no limit.
func WithAutoTerminateHours(hours int) Option {
	return func(a *Adapter) {
		if hours > 0 {
			a.autoTerminateHours = min(hours, MaxAutoTerminateHours)
		}
	}
}

// WithResolver overrides hostname resolution (tests).
func WithResolver(fn func(ctx context.Context, host string) (string, error)) Option {
	return func(a *Adapter) { a.resolve = fn }
}

// NewAdapter creates the adapter. An empty apiKey gives an inert adapter:
// it lists nothing, refuses every lifecycle call and never opens a
// connection. cmd/gpuctl registers the adapter only when a key is set.
func NewAdapter(apiKey string, logger *slog.Logger, clientOpts []ClientOption, opts ...Option) *Adapter {
	if logger == nil {
		logger = slog.Default()
	}
	a := &Adapter{
		client:         NewClient(apiKey, append([]ClientOption{WithLogger(logger)}, clientOpts...)...),
		logger:         logger,
		opPollInterval: 2 * time.Second,
		resolve:        resolveHost,
		rows:           map[string]pricingRow{},
		keyIDs:         map[string]string{},
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Name returns the provider identifier.
func (a *Adapter) Name() string { return ProviderName }

// configured reports whether the adapter has an API key.
func (a *Adapter) configured() bool { return a.client.apiKey != "" }

// Provisionable reports whether Provision can be attempted. False without a
// key, so the engine never spends a placement attempt on an inert adapter.
func (a *Adapter) Provisionable() bool { return a.configured() }

// ListAvailable maps the hosted catalog (GET /pricing) to offerings.
//
// The catalog is public, so the account is probed first (GET
// /billing/balance): a revoked key fails the poll instead of advertising
// machines every launch would be refused on, and an account with no credit
// advertises nothing. A key without the billing:read scope skips the balance
// check; an unfunded launch is then caught at create time.
func (a *Adapter) ListAvailable(ctx context.Context) ([]provider.GPUOffering, error) {
	if !a.configured() {
		return []provider.GPUOffering{}, nil
	}
	ctx, cancel := contextWithDefaultTimeout(ctx, listTimeout)
	defer cancel()

	bal, err := a.client.getBalance(ctx)
	switch {
	case err == nil:
		if bal.BalanceCents <= 0 {
			a.logger.Info("gpuai account has no credit; advertising no offerings")
			a.setRows(nil)
			return []provider.GPUOffering{}, nil
		}
	case isCode(err, "insufficient_scope"):
		// The key works but may not read billing. Carry on.
	default:
		return nil, fmt.Errorf("list available: account probe: %w", mapError(err))
	}

	rows, err := a.client.listPricing(ctx)
	if err != nil {
		return nil, fmt.Errorf("list available: %w", mapError(err))
	}

	offerings := make([]provider.GPUOffering, 0, len(rows))
	byID := make(map[string]pricingRow, len(rows))
	for _, r := range rows {
		o, ok := toOffering(r)
		if !ok {
			continue
		}
		offerings = append(offerings, o)
		if r.OfferingID != "" {
			byID[r.OfferingID] = r
		}
	}
	a.setRows(byID)
	a.logger.Info("listed gpuai offerings", slog.Int("total_offerings", len(offerings)))
	return offerings, nil
}

func (a *Adapter) setRows(rows map[string]pricingRow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if rows == nil {
		rows = map[string]pricingRow{}
	}
	a.rows = rows
}

func (a *Adapter) row(offeringID string) (pricingRow, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.rows[offeringID]
	return r, ok
}

// isCode reports whether err is an API error with the given machine code.
func isCode(err error, code string) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Code == code
}

// sshKeyIDs returns the hosted ids of the given public keys, registering any
// the account does not have yet. Keys are matched by fingerprint.
func (a *Adapter) sshKeyIDs(ctx context.Context, instanceID string, publicKeys []string) ([]string, error) {
	var ids []string
	var listed map[string]string
	list := func() error {
		keys, err := a.client.listSSHKeys(ctx)
		if err != nil {
			return err
		}
		listed = make(map[string]string, len(keys))
		for _, k := range keys {
			listed[k.Fingerprint] = k.ID
		}
		return nil
	}
	for i, pub := range publicKeys {
		fp, err := fingerprint(pub)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		id, ok := a.keyIDs[fp]
		a.mu.Unlock()
		if !ok {
			if listed == nil {
				if err := list(); err != nil {
					return nil, err
				}
			}
			id, ok = listed[fp]
		}
		if !ok {
			k, err := a.client.createSSHKey(ctx, fmt.Sprintf("gpuctl %s %d", instanceID, i+1), pub)
			switch {
			case err == nil:
				id, ok = k.ID, true
			case isStatus(err, http.StatusConflict):
				// Registered between the list and the create.
				if lerr := list(); lerr != nil {
					return nil, lerr
				}
				id, ok = listed[fp]
			default:
				return nil, err
			}
		}
		if !ok || id == "" {
			return nil, errors.New("ssh key could not be registered")
		}
		a.mu.Lock()
		a.keyIDs[fp] = id
		a.mu.Unlock()
		ids = append(ids, id)
	}
	return ids, nil
}

// newIdempotencyKey returns a fresh key for one Provision call. It is reused
// across that call's HTTP retries, so a retried POST never creates a second
// billed instance, and it differs between calls, so a later attempt for the
// same instance id is a new request.
func newIdempotencyKey(instanceID string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "gpuctl-" + instanceID + "-" + hex.EncodeToString(b)
}

// Provision creates a hosted instance.
//
// The hosted create is asynchronous: POST /instances answers with an
// operation, and the instance id is attached to it once the platform has
// placed the launch. Provision waits for that id (or a failure) within its
// deadline. If the deadline passes first it returns the operation as the
// upstream id instead of failing, so the engine keeps tracking a create that
// may still produce a billed machine.
func (a *Adapter) Provision(ctx context.Context, req provider.ProvisionRequest) (*provider.ProvisionResult, error) {
	if !a.configured() {
		return nil, errNotConfigured
	}
	if req.GPUType == "" {
		return nil, fmt.Errorf("provision: gpu type required: %w", provider.ErrInvalidGPUType)
	}
	// The hosted API has no field for a boot script or a private-registry
	// login. Decline before anything is created, as a capacity miss, so the
	// engine moves on to a supplier that can serve the request.
	if req.StartupScript != "" {
		return nil, fmt.Errorf("provision: startup scripts are not supported: %w", provider.ErrNoCapacity)
	}
	if req.RegistryAuth != nil {
		return nil, fmt.Errorf("provision: private registry images are not supported: %w", provider.ErrNoCapacity)
	}

	ctx, cancel := contextWithDefaultTimeout(ctx, provisionTimeout)
	defer cancel()

	create := createInstanceRequest{
		GPUType:  string(req.GPUType),
		GPUCount: req.GPUCount,
		Tier:     string(req.Tier),
		Region:   req.DatacenterLocation,
		// The env-tagged name lets ListProvisioned recognise the instance as
		// ours for the reconciler.
		Name:               instanceid.FormatUpstreamName(req.InstanceID),
		AutoTerminateHours: a.autoTerminateHours,
	}
	if create.GPUCount <= 0 {
		create.GPUCount = 1
	}
	if create.Region == "" {
		create.Region = req.Region
	}
	advertised := 0.0
	if row, ok := a.row(req.UpstreamGPUID); ok && req.UpstreamGPUID != "" &&
		row.GPUType == create.GPUType && row.GPUCount == create.GPUCount {
		// Pin the exact row the catalog advertised. A pin that has left the
		// listing fails as offering_unavailable instead of being replaced.
		create.OfferingID = row.OfferingID
		advertised = row.PricePerHour
	}
	// Always bound the price. The engine's ceiling wins; a caller outside the
	// engine falls back to the advertised price.
	switch {
	case req.MaxCostPerHour > 0:
		create.MaxPricePerHour = &req.MaxCostPerHour
	case advertised > 0:
		create.MaxPricePerHour = &advertised
	}

	image := req.DockerImage
	if req.PinnedImageRef != "" {
		image = req.PinnedImageRef
	}
	if image != "" {
		create.Image = image
		for _, e := range req.Env {
			if create.Env == nil {
				create.Env = map[string]string{}
			}
			create.Env[e.Key] = e.Value
		}
		for _, p := range req.Ports {
			if p.Port == 22 {
				continue
			}
			create.Ports = append(create.Ports, instancePort{Port: p.Port, Protocol: p.Protocol, Primary: p.Primary})
		}
	}

	if len(req.SSHPublicKeys) > 0 {
		ids, err := a.sshKeyIDs(ctx, req.InstanceID, req.SSHPublicKeys)
		if err != nil {
			return nil, fmt.Errorf("provision: ssh keys: %w", mapError(err))
		}
		create.SSHKeyIDs = ids
	}

	op, err := a.client.createInstance(ctx, create, newIdempotencyKey(req.InstanceID))
	if err != nil {
		return nil, fmt.Errorf("provision: %w", mapError(err))
	}

	result := &provider.ProvisionResult{
		Provider:           ProviderName,
		Status:             "creating",
		Region:             create.Region,
		DatacenterLocation: create.Region,
		CostPerHour:        advertised,
	}

	// From here the hosted platform may already be building a machine, so no
	// path below returns an error without an upstream id unless the operation
	// itself reports failure.
	upstreamID, opErr := a.awaitInstanceID(ctx, op)
	if opErr != nil {
		return nil, fmt.Errorf("provision: %w", mapError(opErr))
	}
	result.UpstreamID = upstreamID
	if !strings.HasPrefix(upstreamID, opRefPrefix) {
		if inst, err := a.client.getInstance(ctx, upstreamID); err == nil && inst.PricePerHour > 0 {
			result.CostPerHour = inst.PricePerHour
		}
	}

	a.logger.Info("provisioned provider instance",
		slog.String("provider", ProviderName),
		slog.String("upstream_id", upstreamID),
		slog.String("region", create.Region),
		slog.Float64("cost_per_hour", result.CostPerHour),
	)
	return result, nil
}

// awaitInstanceID polls the create operation until it names its instance or
// fails. When the context ends first it returns the operation reference.
func (a *Adapter) awaitInstanceID(ctx context.Context, op *operation) (string, error) {
	for {
		if op.ResourceID != nil && *op.ResourceID != "" && op.State != "failed" && op.State != "cancelled" {
			return *op.ResourceID, nil
		}
		switch op.State {
		case "failed", "cancelled":
			return "", operationFailure(op)
		case "succeeded":
			return "", errors.New("create operation succeeded without an instance id")
		}
		select {
		case <-ctx.Done():
			return opRefPrefix + op.OperationID, nil
		case <-time.After(a.opPollInterval):
		}
		next, err := a.client.getOperation(ctx, op.OperationID)
		if err != nil {
			if ctx.Err() != nil {
				return opRefPrefix + op.OperationID, nil
			}
			a.logger.Warn("gpuai create operation read failed; will retry",
				slog.String("operation_id", op.OperationID), slog.String("error", err.Error()))
			continue
		}
		op = next
	}
}

// operationFailure turns a failed operation into an apiError so mapError can
// classify it.
func operationFailure(op *operation) error {
	ae := &apiError{Code: "operation_failed"}
	if op.State == "cancelled" {
		ae.Code = "cancelled"
	}
	if op.Error != nil {
		if op.Error.Code != "" {
			ae.Code = op.Error.Code
		}
		if op.Error.CurrentPricePerHour != nil {
			ae.CurrentPrice = *op.Error.CurrentPricePerHour
		}
		if op.Error.MaxPricePerHour != nil {
			ae.MaxPrice = *op.Error.MaxPricePerHour
		}
	}
	return ae
}

// resolveUpstream turns an upstream id into a hosted instance id. For an
// operation reference it reads the operation: pending is true while the
// create has not attached an instance yet, failed when it ended without one.
func (a *Adapter) resolveUpstream(ctx context.Context, upstreamID string) (id string, pending, failed bool, err error) {
	if !strings.HasPrefix(upstreamID, opRefPrefix) {
		return upstreamID, false, false, nil
	}
	op, err := a.client.getOperation(ctx, strings.TrimPrefix(upstreamID, opRefPrefix))
	if err != nil {
		if isStatus(err, http.StatusNotFound) {
			return "", false, true, nil
		}
		return "", false, false, err
	}
	if op.ResourceID != nil && *op.ResourceID != "" {
		return *op.ResourceID, false, false, nil
	}
	switch op.State {
	case "failed", "cancelled", "succeeded":
		return "", false, true, nil
	}
	return "", true, false, nil
}

// GetStatus reads the hosted instance and maps its status, SSH address and
// port. region is unused: the hosted API routes by instance id.
func (a *Adapter) GetStatus(ctx context.Context, upstreamID, region string) (*provider.InstanceStatus, error) {
	_ = region
	if !a.configured() {
		return nil, errNotConfigured
	}
	ctx, cancel := contextWithDefaultTimeout(ctx, statusTimeout)
	defer cancel()

	id, pending, failed, err := a.resolveUpstream(ctx, upstreamID)
	switch {
	case err != nil:
		return nil, fmt.Errorf("get status: %w", mapError(err))
	case pending:
		return &provider.InstanceStatus{UpstreamID: upstreamID, Status: "creating"}, nil
	case failed:
		return &provider.InstanceStatus{UpstreamID: upstreamID, Status: "error"}, nil
	}

	inst, err := a.client.getInstance(ctx, id)
	if err != nil {
		if isStatus(err, http.StatusNotFound) {
			return &provider.InstanceStatus{UpstreamID: upstreamID, Status: "terminated"}, nil
		}
		return nil, fmt.Errorf("get status: %w", mapError(err))
	}

	st := &provider.InstanceStatus{
		UpstreamID:  upstreamID,
		Status:      mapStatus(inst.Status),
		CostPerHour: inst.PricePerHour,
		CreatedAt:   inst.CreatedAt,
		BootDetail:  inst.BootPhase,
	}
	if st.Status == "running" && inst.Connection != nil && inst.Connection.Hostname != "" {
		ip, rerr := a.resolve(ctx, inst.Connection.Hostname)
		if rerr != nil {
			// Report running without an address; the engine keeps polling.
			a.logger.Warn("gpuai ssh host did not resolve",
				slog.String("upstream_id", upstreamID), slog.String("error", rerr.Error()))
			return st, nil
		}
		st.IP = ip
		port := inst.Connection.Port
		if port <= 0 {
			port = 22
		}
		st.Ports = []provider.PortMapping{{IP: ip, PrivatePort: 22, PublicPort: port, Protocol: "tcp"}}
	}
	return st, nil
}

// Terminate terminates the hosted instance. Idempotent: an instance that is
// already gone is success. A create that has not attached its instance yet
// cannot be terminated, so it returns an error and the engine retries.
func (a *Adapter) Terminate(ctx context.Context, upstreamID, region string) error {
	_ = region
	if !a.configured() {
		return errNotConfigured
	}
	ctx, cancel := contextWithDefaultTimeout(ctx, terminateTimeout)
	defer cancel()

	id, pending, failed, err := a.resolveUpstream(ctx, upstreamID)
	switch {
	case err != nil:
		return fmt.Errorf("terminate: %w", mapError(err))
	case failed:
		return nil
	case pending:
		return errors.New("terminate: the create is still in progress upstream; retry")
	}

	if err := a.client.deleteInstance(ctx, id); err != nil {
		if isStatus(err, http.StatusNotFound) {
			a.logger.Info("provider instance already gone; terminate is idempotent",
				slog.String("provider", ProviderName), slog.String("upstream_id", upstreamID))
			return nil
		}
		return fmt.Errorf("terminate: %w", mapError(err))
	}
	a.logger.Info("terminated provider instance",
		slog.String("provider", ProviderName), slog.String("upstream_id", upstreamID))
	return nil
}

// ListProvisioned lists the account's live instances that this deployment
// created, for the reconciler's orphan detection. Instances are matched on
// the env-tagged name set at Provision, so machines launched on the same
// GPU.ai account from the dashboard or another deployment are never reported.
func (a *Adapter) ListProvisioned(ctx context.Context) ([]provider.ProvisionedInstance, error) {
	if !a.configured() {
		return nil, provider.ErrNotImplemented
	}
	ctx, cancel := contextWithDefaultTimeout(ctx, listTimeout)
	defer cancel()

	rows, err := a.client.listInstances(ctx)
	if err != nil {
		return nil, fmt.Errorf("list provisioned: %w", mapError(err))
	}
	var out []provider.ProvisionedInstance
	for _, r := range rows {
		if r.Name == nil || !instanceid.IsOurs(*r.Name) {
			continue
		}
		status := mapStatus(r.Status)
		if status == "terminated" {
			continue
		}
		out = append(out, provider.ProvisionedInstance{
			UpstreamID: r.ID,
			Name:       *r.Name,
			Region:     r.Region,
			Status:     status,
		})
	}
	return out, nil
}
