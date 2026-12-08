package public_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/api/public"
	"github.com/gpuai-dev/gpuai-oss/internal/sshkey/sshkeytest"
)

// createKey posts a key through the public handler and returns the response
// plus the single row the store holds afterwards ("" when nothing was stored).
func createKey(t *testing.T, publicKey string) (status int, body string, fingerprint, stored string) {
	t.Helper()
	stub := newStubSSHKeyDB()
	deps := public.PublicDepsWithSSHKeyStore(public.PublicDeps{}, stub)
	w := invokeWithAPIKey(t, deps, http.MethodPost, "/v1/ssh-keys", "org-A", "user-A",
		map[string]string{"name": "laptop", "public_key": publicKey})
	body = w.Body.String()
	var got public.SSHKey
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.keys) > 1 {
		t.Fatalf("store holds %d rows after one create", len(stub.keys))
	}
	for _, k := range stub.keys {
		stored = k.PublicKey
	}
	return w.Code, body, got.Fingerprint, stored
}

// TestHandleCreateSSHKey_AcceptsNormalKeys: the keys customers actually send
// (each accepted family, with a comment, with the trailing newline a .pub file
// ends in) are accepted, the fingerprint is the one ssh-keygen prints, and the
// stored value is the one-line canonical form.
func TestHandleCreateSSHKey_AcceptsNormalKeys(t *testing.T) {
	for _, tc := range []struct{ name, in, wantStored, wantFP string }{
		{"ed25519 with comment", sshkeytest.Ed25519A, sshkeytest.Ed25519A, sshkeytest.Ed25519AFingerprint},
		{"rsa with comment", sshkeytest.RSA, sshkeytest.RSA, sshkeytest.RSAFingerprint},
		{"ecdsa with comment", sshkeytest.ECDSA, sshkeytest.ECDSA, sshkeytest.ECDSAFingerprint},
		{"file contents with final newline", sshkeytest.Ed25519A + "\n", sshkeytest.Ed25519A, sshkeytest.Ed25519AFingerprint},
		{"windows file contents", "  " + sshkeytest.RSA + "\r\n", sshkeytest.RSA, sshkeytest.RSAFingerprint},
		{"no comment", strings.Join(strings.Fields(sshkeytest.ECDSA)[:2], " "), strings.Join(strings.Fields(sshkeytest.ECDSA)[:2], " "), sshkeytest.ECDSAFingerprint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, fp, stored := createKey(t, tc.in)
			if status != http.StatusCreated {
				t.Fatalf("status %d, want 201; body=%s", status, body)
			}
			if fp != tc.wantFP {
				t.Errorf("fingerprint %q, want %q", fp, tc.wantFP)
			}
			if stored != tc.wantStored {
				t.Errorf("stored %q, want canonical %q", stored, tc.wantStored)
			}
		})
	}
}

// TestHandleCreateSSHKey_RejectsMoreThanOneKeyLine: a value that is more than
// one clean key line is refused with 422 and nothing is stored.
func TestHandleCreateSSHKey_RejectsMoreThanOneKeyLine(t *testing.T) {
	a, b := sshkeytest.Ed25519A, sshkeytest.Ed25519B
	for _, tc := range []struct{ name, in, wantDetail string }{
		{"two keys", a + "\n" + b, "single line"},
		{"key then other lines", a + "\nSSHEOF\ntouch /tmp/owned", "single line"},
		{"other line then key", "SSHEOF\n" + a, "single line"},
		{"carriage return", a + "\r" + b, "single line"},
		{"windows line ending between keys", a + "\r\n" + b, "single line"},
		{"NUL byte", a + "\x00" + b, "single line"},
		{"command option", `command="/bin/date" ` + a, "options"},
		{"from option", `from="10.0.0.0/8" ` + a, "options"},
		{"restrict flag", "restrict " + a, "options"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, _, stored := createKey(t, tc.in)
			if status != http.StatusUnprocessableEntity {
				t.Fatalf("status %d, want 422; body=%s", status, body)
			}
			var p public.Problem
			if err := json.Unmarshal([]byte(body), &p); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if p.Code != "validation_failed" || !strings.Contains(p.Detail, tc.wantDetail) {
				t.Errorf("problem = code %q detail %q, want validation_failed mentioning %q", p.Code, p.Detail, tc.wantDetail)
			}
			if stored != "" {
				t.Errorf("a refused key was stored: %q", stored)
			}
		})
	}
}

// TestHandleCreateSSHKey_CommentIsCleaned: a comment is kept so the customer
// can tell keys apart in authorized_keys, but only as plain characters.
func TestHandleCreateSSHKey_CommentIsCleaned(t *testing.T) {
	body := strings.Join(strings.Fields(sshkeytest.Ed25519A)[:2], " ")
	status, resp, fp, stored := createKey(t, body+" me & you; $(id) `id`")
	if status != http.StatusCreated {
		t.Fatalf("status %d, want 201; body=%s", status, resp)
	}
	if fp != sshkeytest.Ed25519AFingerprint {
		t.Errorf("fingerprint %q changed with the comment", fp)
	}
	if want := body + " me _ you_ __id_ _id_"; stored != want {
		t.Errorf("stored %q, want %q", stored, want)
	}
}
