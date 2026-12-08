package cliauth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnownHostsPath(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	dir := filepath.Join(cfg, "gpu", "known_hosts")

	if got, want := KnownHostsPath("gpu-abcd1234"), filepath.Join(dir, "gpu-abcd1234"); got != want {
		t.Errorf("KnownHostsPath = %q, want %q", got, want)
	}
	// Two instances never share a file.
	if KnownHostsPath("gpu-aaaa0001") == KnownHostsPath("gpu-aaaa0002") {
		t.Error("two instances share a known_hosts file")
	}
	// An id that is not a plain name can never leave the directory or carry
	// characters ssh or a shell would act on.
	for _, id := range []string{"../../etc/passwd", "a/b", ".", "..", "", "a b", "a\nb", "-oProxyCommand=x", "%h", strings.Repeat("x", 300)} {
		got := KnownHostsPath(id)
		if filepath.Dir(got) != dir {
			t.Errorf("KnownHostsPath(%q) = %q leaves %q", id, got, dir)
		}
		if base := filepath.Base(got); !strings.HasPrefix(base, "id-") || len(base) != 35 {
			t.Errorf("KnownHostsPath(%q) file name %q is not a hash name", id, base)
		}
	}
}

func TestEnsureAndForgetKnownHost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := EnsureKnownHostsDir(); err != nil {
		t.Fatalf("EnsureKnownHostsDir: %v", err)
	}
	info, err := os.Stat(KnownHostsDir())
	if err != nil || !info.IsDir() {
		t.Fatalf("known_hosts directory missing: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("directory mode %o, want 700", perm)
	}
	path := KnownHostsPath("gpu-abcd1234")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ForgetKnownHost("gpu-abcd1234"); err != nil {
		t.Fatalf("ForgetKnownHost: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file still present after ForgetKnownHost: %v", err)
	}
	if err := ForgetKnownHost("gpu-abcd1234"); err != nil {
		t.Errorf("ForgetKnownHost on a missing file: %v", err)
	}
}
