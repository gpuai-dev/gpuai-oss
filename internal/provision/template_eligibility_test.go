// Tests for the provider custom-image gate (SupportsCustomImage).
//
// The template GPU-eligibility / auto-select path is exercised
// end-to-end against the real engine in engine_template_autoselect_test.go —
// SelectProviderCandidates filters the per-provider provider.GPUOffering set by
// the template's VRAM floor and composes with this custom-image gate. (The
// earlier filterEligibleOfferings helper, which filtered the provider-anonymized
// availability set, was never wireable into that loop and has been removed.)

package provision

import "testing"

// TestSupportsCustomImage pins the provider allow/deny table.
func TestSupportsCustomImage(t *testing.T) {
	cases := []struct {
		provider string
		want     bool
	}{
		{"podco", true},
		{"generic", true},
		// marketco honors DockerImage natively (adapter default-images otherwise) —
		// leaving it out of the allow-list made certified/framework launches on
		// marketco silently boot the adapter's stock pytorch default.
		{"marketco", true},
		{"vmimageco", false},
		{"fixedimageco", false},
	}
	for _, tc := range cases {
		if got := SupportsCustomImage(tc.provider); got != tc.want {
			t.Errorf("SupportsCustomImage(%q) = %v; want %v", tc.provider, got, tc.want)
		}
	}
}
