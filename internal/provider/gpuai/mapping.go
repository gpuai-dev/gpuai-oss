package gpuai

import (
	"context"
	"fmt"
	"net"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// ProviderName is the adapter's registry name. It appears in server logs,
// PROVIDERS_DISABLED and per-adapter variables, never in an API response.
const ProviderName = "gpuai"

// slowBootEstimateMinutes is the create-to-ready estimate for hosted rows
// that are not instant_boot.
const slowBootEstimateMinutes = 5

// toOffering maps one hosted pricing row to the engine's offering model. ok
// is false for rows the engine cannot place: an unknown GPU type or tier, no
// stock, or no price.
func toOffering(r pricingRow) (provider.GPUOffering, bool) {
	gpuType, known := provider.CanonicalizeGPUType(r.GPUType)
	if !known || r.GPUCount <= 0 || r.Available <= 0 || r.PricePerHour <= 0 || r.Region == "" {
		return provider.GPUOffering{}, false
	}
	var tier provider.InstanceTier
	switch r.Tier {
	case string(provider.TierOnDemand):
		tier = provider.TierOnDemand
	case string(provider.TierSpot):
		tier = provider.TierSpot
	default:
		return provider.GPUOffering{}, false
	}
	storage := r.InstanceDiskGB
	if storage == 0 {
		storage = r.StorageGB
	}
	o := provider.GPUOffering{
		Provider: ProviderName,
		GPUType:  gpuType,
		GPUCount: r.GPUCount,
		CPUCores: r.CPUCores,
		RAMGB:    r.RAMGB,
		// The hosted price is already the whole-instance rate.
		PricePerHour:       r.PricePerHour,
		StorageGB:          storage,
		Tier:               tier,
		Region:             r.Region,
		DatacenterLocation: r.Region,
		StockStatus:        "available",
		AvailableCount:     r.Available,
		// The hosted offering id pins a launch to the exact row that was
		// advertised. It stays server-side.
		UpstreamGPUID: r.OfferingID,
	}
	switch r.CapacityClass {
	case provider.CapacityClassSecure, provider.CapacityClassCommunity:
		o.CapacityClass = r.CapacityClass
	}
	if !r.InstantBoot {
		o.ProvisioningEstimateMinutes = slowBootEstimateMinutes
	}
	return o, true
}

// mapStatus maps a hosted instance status to the engine's vocabulary
// (creating, running, terminated, error).
func mapStatus(status string) string {
	switch status {
	case "running", "unreachable":
		// unreachable is a degraded reading of a running instance. gpuctl's
		// own health monitor decides what to do about the SSH path.
		return "running"
	case "allocating", "starting":
		return "creating"
	case "stopping", "stopped", "terminated":
		return "terminated"
	case "error":
		return "error"
	}
	return "creating"
}

// fingerprint returns the SHA256 fingerprint of an authorized_keys line, the
// form the hosted API reports for a registered key.
func fingerprint(publicKey string) (string, error) {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(publicKey)))
	if err != nil {
		return "", fmt.Errorf("parse ssh public key: %w", err)
	}
	return ssh.FingerprintSHA256(pk), nil
}

// resolveHost returns an IP address for the hosted SSH endpoint. The engine
// stores an instance's address as an IP, and the hosted API reports a
// hostname.
func resolveHost(ctx context.Context, host string) (string, error) {
	if net.ParseIP(host) != nil {
		return host, nil
	}
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		return "", err
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			return a, nil
		}
	}
	if len(addrs) > 0 {
		return addrs[0], nil
	}
	return "", fmt.Errorf("no address for host")
}
