package manifest

import _ "embed"

// EmbeddedManifestJSON is the binary-embedded pinned-environment manifest: the
// operator-curated, per-GPU-SKU driver/CUDA/certified-image contract that ships
// inside the gpuctl binary. It is the single server-controlled source
// of image references — no customer-supplied image string ever reaches a
// provider adapter. Mirrors internal/template/catalog/embed.go so the two
// embedded-catalog packages stay structurally aligned.
//
// The manifest carries the per-GPU rows, the toolkit→driver-floor table, and
// the framework image catalog.
//
//go:embed manifest.json
var EmbeddedManifestJSON []byte
