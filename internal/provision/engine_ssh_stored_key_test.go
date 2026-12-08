package provision

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
	"github.com/gpuai-dev/gpuai-oss/internal/sshkey/sshkeytest"
)

// storedKey builds an org-1 key row holding value exactly as given, the way a
// row written before keys were stored in canonical form may look.
func storedKey(id, value string) db.SSHKey {
	return db.SSHKey{SSHKeyID: id, OrgID: "org-1", UserID: "admin-1", PublicKey: value, AttachOnProvision: true}
}

// TestProvision_StoredKeyHeldToOneLine: whatever a stored row holds, a launch
// hands the supplier (and the boot script, which is built from the same list)
// one clean line per row: the key the customer was shown a fingerprint for.
// Extra lines, a second key hidden behind the first, and a trailing newline
// are all left behind.
func TestProvision_StoredKeyHeldToOneLine(t *testing.T) {
	stub := onDemandStub("up-stored", "us-west")
	fake := fakeWithKeys(
		storedKey("k-clean", sshkeytest.Ed25519A),
		storedKey("k-newline", sshkeytest.RSA+"\n"),
		storedKey("k-hidden-second", sshkeytest.ECDSA+"\n"+sshkeytest.For("hidden")),
		storedKey("k-old-shape", sshkeytest.Ed25519B+"\nSSHEOF\ntouch /tmp/owned"),
	)
	e := newProvisionUnitEngine(stub, fake)

	req := onDemandRequest()
	req.UserID = "admin-1"
	req.IsAdmin = true
	if _, err := e.Provision(context.Background(), req); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	got := resolvedPubKeys(t, stub)
	want := []string{sshkeytest.Ed25519A, sshkeytest.RSA, sshkeytest.ECDSA, sshkeytest.Ed25519B}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("supplier received %q, want one clean line per stored row %q", got, want)
	}
	for _, k := range got {
		if strings.ContainsAny(k, "\r\n") {
			t.Errorf("key sent to the supplier holds a line break: %q", k)
		}
	}
}

// TestProvision_UnusableStoredKeyIsLeftOut: a row that holds no key at all is
// not installed. With another usable key the launch goes ahead on that key;
// when it was the only key, the launch is refused like any keyless launch
// without a web console, not started unreachable.
func TestProvision_UnusableStoredKeyIsLeftOut(t *testing.T) {
	t.Run("another key remains", func(t *testing.T) {
		stub := onDemandStub("up-unusable", "us-west")
		e := newProvisionUnitEngine(stub, fakeWithKeys(
			storedKey("k-bad", "SSHEOF\ntouch /tmp/owned"),
			storedKey("k-good", sshkeytest.Ed25519A),
		))
		req := onDemandRequest()
		req.UserID = "admin-1"
		req.IsAdmin = true
		if _, err := e.Provision(context.Background(), req); err != nil {
			t.Fatalf("Provision: %v", err)
		}
		if got := resolvedPubKeys(t, stub); !slices.Equal(got, []string{sshkeytest.Ed25519A}) {
			t.Fatalf("supplier received %q, want only the usable key", got)
		}
	})
	t.Run("it was the only key", func(t *testing.T) {
		stub := onDemandStub("up-unusable-only", "us-west")
		e := newProvisionUnitEngine(stub, fakeWithKeys(storedKey("k-bad", "SSHEOF\ntouch /tmp/owned")))
		req := onDemandRequest()
		req.UserID = "admin-1"
		req.IsAdmin = true
		if _, err := e.Provision(context.Background(), req); !errors.Is(err, ErrSSHKeysNotFound) {
			t.Fatalf("Provision error = %v, want ErrSSHKeysNotFound", err)
		}
		if len(stub.provisionReqs) != 0 {
			t.Fatalf("supplier was called %d times for a launch with no usable key", len(stub.provisionReqs))
		}
	})
}
