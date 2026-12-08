package tunnel

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The frpc and ttyd downloads run as root on every instance, so the script
// must check each against the checksum pinned with its version before it is
// unpacked or made executable.
func TestRenderBootstrap_DownloadsAreChecksumVerified(t *testing.T) {
	data := validFRPBootstrapData()
	data.TerminalPort = 7681
	data.AppBasicAuthUser = "u"
	data.AppBasicAuthPass = "p"
	script, err := RenderBootstrap(data)
	if err != nil {
		t.Fatalf("RenderBootstrap: %v", err)
	}
	for _, want := range []string{
		`FRP_SHA256="` + FRPCSHA256 + `"`,
		`TTYD_SHA256="` + TtydSHA256 + `"`,
		`gpuai_sha256_ok "$GPUAI_FRP_WORK/frp.tar.gz" "$FRP_SHA256"`,
		`gpuai_sha256_ok /var/tmp/gpuai-ttyd "$TTYD_SHA256"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("bootstrap is missing %q", want)
		}
	}
	// The check sits between the download and the first use of the file.
	frpCheck := strings.Index(script, `gpuai_sha256_ok "$GPUAI_FRP_WORK/frp.tar.gz"`)
	frpUnpack := strings.Index(script, `tar xzf "$GPUAI_FRP_WORK/frp.tar.gz"`)
	if frpCheck < 0 || frpUnpack < 0 || frpCheck > frpUnpack {
		t.Error("the frp tarball is unpacked before its checksum is checked")
	}
	ttydCheck := strings.Index(script, `gpuai_sha256_ok /var/tmp/gpuai-ttyd`)
	ttydExec := strings.Index(script, `chmod +x /usr/local/bin/.gpuai-ttyd.new`)
	if ttydCheck < 0 || ttydExec < 0 || ttydCheck > ttydExec {
		t.Error("ttyd is made executable before its checksum is checked")
	}
	for _, sum := range []string{FRPCSHA256, TtydSHA256} {
		if !sha256Regex.MatchString(sum) {
			t.Errorf("pinned checksum %q is not a SHA-256", sum)
		}
	}
}

// A caller that overrides a version gets that version's checksum only if it
// supplies one: the pinned checksum is never applied to another release.
func TestRenderBootstrap_ChecksumFollowsTheVersion(t *testing.T) {
	data := validFRPBootstrapData()
	data.FRPVersion = "0.99.0"
	script, err := RenderBootstrap(data)
	if err != nil {
		t.Fatalf("RenderBootstrap: %v", err)
	}
	if strings.Contains(script, FRPCSHA256) || !strings.Contains(script, `FRP_SHA256=""`) {
		t.Error("the pinned checksum was applied to a different frp version")
	}

	other := strings.Repeat("ab", 32)
	data.FRPCSHA256 = other
	script, err = RenderBootstrap(data)
	if err != nil {
		t.Fatalf("RenderBootstrap: %v", err)
	}
	if !strings.Contains(script, `FRP_SHA256="`+other+`"`) {
		t.Error("a supplied checksum was not rendered")
	}

	for _, bad := range []string{"abc", strings.Repeat("g", 64), other + `"; touch /tmp/x; "`, strings.ToUpper(other)} {
		data.FRPCSHA256 = bad
		if _, err := RenderBootstrap(data); err == nil {
			t.Errorf("FRPCSHA256 %q was accepted", bad)
		}
		data.FRPCSHA256 = ""
		data.TtydSHA256 = bad
		if _, err := RenderBootstrap(data); err == nil {
			t.Errorf("TtydSHA256 %q was accepted", bad)
		}
		data.TtydSHA256 = ""
	}
}

// TestBootstrapChecksumFunction runs the script's own gpuai_sha256_ok under
// bash: the right checksum passes, a wrong one or a changed file fails, and
// a host without sha256sum cannot pass.
func TestBootstrapChecksumFunction(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	script, err := RenderBootstrap(validFRPBootstrapData())
	if err != nil {
		t.Fatalf("RenderBootstrap: %v", err)
	}
	start := strings.Index(script, "gpuai_sha256_ok() {")
	end := strings.Index(script[start:], "\n}\n")
	if start < 0 || end < 0 {
		t.Fatal("gpuai_sha256_ok not found in the rendered script")
	}
	fn := script[start : start+end+3]

	dir := t.TempDir()
	// Tools the function needs, on a PATH of our own. sha256sum is not on
	// every development machine, so stand in for it with shasum when needed.
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if real, err := exec.LookPath("sha256sum"); err == nil {
		if err := os.Symlink(real, filepath.Join(bin, "sha256sum")); err != nil {
			t.Fatal(err)
		}
	} else if shasum, err := exec.LookPath("shasum"); err == nil {
		shim := "#!/bin/sh\nexec " + shasum + " -a 256 \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "sha256sum"), []byte(shim), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Skip("no sha256sum or shasum available")
	}
	cut, err := exec.LookPath("cut")
	if err != nil {
		t.Skip("cut not available")
	}
	if err := os.Symlink(cut, filepath.Join(bin, "cut")); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cut, filepath.Join(empty, "cut")); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "download")
	content := []byte("the real artifact\n")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	good := hex.EncodeToString(sum[:])

	run := func(path, target, want string) bool {
		cmd := exec.Command(bash, "-c", fn+"\ngpuai_sha256_ok \"$1\" \"$2\"", "bash", target, want)
		cmd.Env = []string{"PATH=" + path}
		return cmd.Run() == nil
	}
	if !run(bin, file, good) {
		t.Error("the correct checksum was rejected")
	}
	if run(bin, file, strings.Repeat("0", 64)) {
		t.Error("a wrong checksum was accepted")
	}
	if !run(bin, file, "") {
		t.Error("with no pinned checksum the check must pass")
	}
	if run(bin, filepath.Join(dir, "missing"), good) {
		t.Error("a missing file was accepted")
	}
	if run(empty, file, good) {
		t.Error("the check passed on a host without sha256sum")
	}
	// The same file with one byte changed no longer passes.
	if err := os.WriteFile(file, []byte("the real artifacT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if run(bin, file, good) {
		t.Error("a modified file was accepted")
	}
}
