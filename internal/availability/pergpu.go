package availability

// pergpu.go owns the ONE derivation of a per-GPU hourly rate from a whole-node
// rate. Every surface that speaks "$/GPU/hr" — the pricing comparison, the
// public catalog teaser, the market history rollup — divides here and nowhere
// else.
//
// It is exported and shared because a duplicate copy of this divide is how a
// whole-node rate ends up compared against somebody else's PER-GPU quote: an
// 8-GPU node at $40.00 is $5.00 per GPU, and set beside a $10.00 per-GPU
// quote it reads as four times the price when it is half. A second copy of
// this logic is a second chance to diverge on the zero-guard or the rounding,
// at a seam nobody looks at, producing a materially false public price claim.

// PerGPUHourly converts a whole-node hourly rate to a per-GPU hourly rate.
//
// An unreported or nonsensical GPUCount is treated as a single GPU, which
// leaves the price unchanged — the honest degrade, since the alternative is
// inventing a discount we cannot substantiate.
//
// The result is deliberately UNROUNDED. Rounding belongs at render time; a
// helper that rounded would make every caller's precision depend on which
// surface asked, which is the divergence this file exists to prevent.
func PerGPUHourly(nodePrice float64, gpuCount int) float64 {
	if gpuCount < 1 {
		return nodePrice
	}
	return nodePrice / float64(gpuCount)
}

// EffectiveGPUCount is the count PerGPUHourly actually divided by, so tie
// comparisons rank an unreported count the same way the price treats it.
//
// It lives beside PerGPUHourly and MUST move with it: splitting the two lets a
// caller rank on a raw count while pricing on a floored one, re-opening exactly
// the divergence the shared helper closes.
func EffectiveGPUCount(gpuCount int) int {
	if gpuCount < 1 {
		return 1
	}
	return gpuCount
}
