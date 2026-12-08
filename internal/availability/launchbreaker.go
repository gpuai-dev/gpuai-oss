package availability

import (
	"strconv"
	"time"
)

// Launch-outcome breaker.
//
// The poller's Breaker trips when a provider's availability API ERRORS. It is
// blind to a different failure mode: a provider's stock endpoint stays healthy
// and keeps advertising capacity its scheduler cannot place, so every create
// is accepted and dies in ERROR seconds later. No API error, no trip — the
// catalog keeps selling a SKU that cannot boot.
//
// The launch-outcome breaker closes that gap by scoring what actually
// happened to launches, not what the provider claims: the provision engine
// records a failure when an upstream reports terminated/error before ever
// running, and a success when an upstream first reports running. It reuses
// the same Breaker state machine, keyed per (provider, gpu_type) via
// LaunchKey rather than per provider — one GPU type can be dead while the
// same provider's other types provision fine, and suppressing the whole
// supplier for one dead SKU would be over-broad.
//
// Consumers:
//   - the availability poller drops Sheddable keys (tripped AND inside the
//     cooldown) from the customer catalog — the row vanishes, mirroring the
//     zero-stock UX, so customers cannot pin an offering our own outcomes
//     say is dead. The hiding is deliberately cooldown-BOUNDED: a hidden
//     SKU generates no traffic, so nothing could ever heal it — after the
//     cooldown the row returns and real launches become the probes;
//   - the provision engine's candidate selection calls Allow per offering,
//     so a tripped SKU is skipped at placement and a cooled-down one gets
//     half-open probe launches — which the upstream-terminal failover
//     rescues invisibly if the probe dies. Between cooldown expiry
//     and the first recorded outcome every concurrent matching launch is
//     admitted (Allow in half-open is not a single-probe latch); that
//     ~one-boot-cycle herd is bounded by the immediate re-trip on the
//     first failure, and the failover rescues each admitted launch.
//
// Both consumers share ONE Breaker instance (wired in cmd/gpuctl/deps.go);
// state is in-memory and resets on restart, the same deliberate trade-off as
// the poller breaker.
const (

	// The windowed-rate trip rule (see NewRateBreaker), keyed per
	// (provider, gpu_type, gpu_count).
	//
	// Trip when at least MinSamples of the last Window outcomes are recorded and
	// the failure rate over them is >= FailRate.
	//
	//   The rule has to separate two kinds of shape that sit close together:
	//   one that fails about four launches in five, which is dead and should
	//   trip, and one that fails a little over three in five, which is flaky
	//   but still places and should keep selling. Shapes that fail nearly
	//   every launch, and healthy shapes near an ordinary background failure
	//   rate, are comfortably outside that band.
	//
	//   Window 20, not 10, because the window QUANTIZES the achievable rate. At
	//   window 10 the only thresholds are multiples of 10%: 0.70 trips the
	//   three-in-five shape as soon as one window happens to hold 7 failures,
	//   and 0.80 stops tripping the four-in-five one. Neither separates the
	//   pair. Window 20 gives 5% steps, so 0.75 trips at 15/20 = 75%, above
	//   the first (12-13/20) and at or below the second (15-16/20). The
	//   steady-state test in ratebreaker_test.go pins this.
	//
	//   MinSamples 5 over 4: 4 reacts one launch sooner, but 4 samples means
	//   3 failures trip a key, which a genuinely 40%-failure shape hits ~18%
	//   of the time by chance, against ~8.7% for 4-of-5. Halving the
	//   false-trip probability is worth one launch.
	DefaultLaunchBreakerWindow     = 20
	DefaultLaunchBreakerMinSamples = 5
	DefaultLaunchBreakerFailRate   = 0.75

	// DefaultLaunchBreakerCooldown is how long a tripped SKU stays fully
	// suppressed before half-open probe launches are allowed. Sized to how
	// capacity droughts behave (capacity comes and goes over tens of
	// minutes), not the 60s API-breaker default — a drought does not clear
	// in a minute.
	DefaultLaunchBreakerCooldown = 10 * time.Minute
)

// LaunchKey is the launch-outcome breaker's state key: one circuit per
// (provider, canonical gpu_type, gpu_count). The separator cannot appear in a
// registry provider name or a canonical gpu_type, so keys never collide.
//
// gpu_count is part of the key because placement succeeds or fails per SHAPE,
// not per GPU model. One provider can place a single GPU of a type almost
// every time while its 4-GPU and 8-GPU shapes of the same type fail every
// launch.
//
// Keyed only on (provider, gpu_type), those shapes share ONE circuit, and
// neither outcome is acceptable: the x1 successes keep resetting the counter so
// the dead x4 keeps selling, or the x4 failures trip the circuit and suppress a
// healthy SKU that customers are buying happily. A 4-GPU placement needs
// four free GPUs on one host; a 1-GPU placement needs one. Those are different
// questions about the provider's fleet and deserve different circuits.
//
// This only makes the breaker more PRECISE. Splitting one circuit into several
// cannot newly suppress capacity that a coarser key left healthy — each shape
// now trips on its own evidence.
func LaunchKey(providerName, gpuType string, gpuCount int) string {
	// An unset count normalizes to 1 rather than minting an "x0" circuit.
	// The two sides of this breaker must agree on the key or it silently stops
	// working: placement reads it from GPUOffering.GPUCount (always >= 1) while
	// the outcome recorders read it from the instance row. A caller that leaves
	// the count zero would record failures against a key no Allow ever looks
	// up — the circuit would never trip and nothing would report an error.
	if gpuCount < 1 {
		gpuCount = 1
	}
	return providerName + "|" + gpuType + "|x" + strconv.Itoa(gpuCount)
}
