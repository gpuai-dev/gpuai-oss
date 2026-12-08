package reconcile

import "testing"

func TestParseOurInstanceID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Canonical "gpu-<8hex>" — the real format provision.generateInstanceID
		// mints and every adapter sets as the upstream Name. Returns the FULL
		// id (with prefix) so it matches instance.InstanceID.
		{"gpu-0a1b2c3d", "gpu-0a1b2c3d"},
		{"gpu-4e5f6a7b", "gpu-4e5f6a7b"},
		{"gpu-8c9d0e1f", "gpu-8c9d0e1f"},

		// All-hex suffix incl. a-f and digits, boundary values.
		{"gpu-deadbeef", "gpu-deadbeef"},
		{"gpu-00000000", "gpu-00000000"},

		// Uppercase normalizes to lowercase (a provider may upcase the Name).
		{"GPU-0A1B2C3D", "gpu-0a1b2c3d"},

		// Surrounding whitespace tolerated.
		{"  gpu-0a1b2c3d \n", "gpu-0a1b2c3d"},

		// Foreign / non-matching names — these MUST return "" so the reconciler
		// (in enforce mode) never terminates an instance launched outside
		// gpu-ai under a shared upstream API key (tenant isolation).
		{"", ""},
		{"my-experiment", ""},
		{"team-pod-001", ""},
		{"gpu-1234567", ""},          // 7 hex — too short
		{"gpu-123456789", ""},        // 9 hex — too long
		{"gpu-deadbeeg", ""},         // 'g' is not hex
		{"0a1b2c3d", ""},             // missing "gpu-" prefix
		{"gpu-0a1b2c3d-extra", ""},   // trailing junk
		{"job-gpu-0a1b2c3d", ""},     // embedded, not a clean prefix
		{"gpu-0a1b2c3d gpu-aab", ""}, // two tokens / wrong length

		// The old UUID forms are now REJECTED — we never minted UUIDs, and
		// accepting them let a foreign UUID-named VM parse as ours.
		{"0529c75e-1234-5678-9abc-def012345678", ""},
		{"gpu-0529c75e-1234-5678-9abc-def012345678", ""},
	}

	for _, c := range cases {
		got := parseOurInstanceID(c.in)
		if got != c.want {
			t.Errorf("parseOurInstanceID(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

func TestIsNotFoundErr(t *testing.T) {
	if isNotFoundErr(nil) {
		t.Error("nil error should not be not-found")
	}
	cases := []struct {
		err  error
		want bool
	}{
		{errString("instance not found"), true},
		{errString("HTTP 404 from upstream"), true},
		{errString("connection refused"), false},
		{errString(""), false},
	}
	for _, c := range cases {
		if got := isNotFoundErr(c.err); got != c.want {
			t.Errorf("isNotFoundErr(%q) = %v; want %v", c.err.Error(), got, c.want)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
