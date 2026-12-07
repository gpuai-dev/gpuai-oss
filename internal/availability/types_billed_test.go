package availability

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// TestToAvailableOffering_Billed checks that the billed class is derived from
// the provider at cache-write time and that it is the only thing about the
// provider that reaches the customer-facing row.
func TestToAvailableOffering_Billed(t *testing.T) {
	base := provider.GPUOffering{
		GPUType: provider.GPUTypeRTX4090, GPUCount: 1, PricePerHour: 0.44,
		Tier: provider.TierOnDemand, Region: "us-east", AvailableCount: 1,
	}
	for name, want := range map[string]bool{"gpuai": true, "vultr": true, "generic": false} {
		o := base
		o.Provider = name
		o.UpstreamGPUID = "hosted-offering-id"
		got := ToAvailableOffering(o, 0, 0, 0, 100, 0)
		if got.Billed != want {
			t.Errorf("provider %s: Billed = %v, want %v", name, got.Billed, want)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if s := strings.ToLower(string(raw)); strings.Contains(s, name) || strings.Contains(s, "hosted-offering-id") {
			t.Errorf("provider %s: the row leaks supplier identity: %s", name, raw)
		}
	}
}
