package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/cliauth"
)

// TestInstancesSSH_PrintEmitsCommand asserts --print prints a correct ssh
// command line including all the option flags and copy-paste-safe quoting.
func TestInstancesSSH_PrintEmitsCommand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "gpu-abc", "status": "running", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
			"connection": map[string]any{
				"hostname":    "ssh.example.com",
				"port":        10042,
				"ssh_command": "ssh -p 10042 root@ssh.example.com",
			},
		})
	}))
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := newRootCmd()
	root.SetArgs([]string{"instances", "ssh", "--print", "gpu-abc"})
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	wants := []string{
		"ssh",
		"-p 10042",
		"-o StrictHostKeyChecking=accept-new",
		"-o UserKnownHostsFile=" + cliauth.KnownHostsPath("gpu-abc"),
		"-o LogLevel=ERROR",
		"-o ServerAliveInterval=60",
		"root@ssh.example.com",
	}
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output missing %q in: %s", w, out)
		}
	}
}

// TestInstancesSSH_ExecArgv replaces execSSH with a capturing fake to
// verify the EXACT argv passed to syscall.Exec. This is the only way to
// observe syscall.Exec behavior — the real call never returns.
func TestInstancesSSH_ExecArgv(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "gpu-abc", "status": "running", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
			"connection": map[string]any{
				"hostname": "ssh.example.com", "port": 10042,
				"ssh_command": "ssh -p 10042 root@ssh.example.com",
			},
		})
	}))
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	var captured struct {
		host       string
		port       int
		knownHosts string
		extra      []string
	}
	oldExec := execSSH
	execSSH = func(host string, port int, knownHosts string, extraArgs []string) error {
		captured.host = host
		captured.port = port
		captured.knownHosts = knownHosts
		captured.extra = extraArgs
		return nil // pretend exec succeeded
	}
	defer func() { execSSH = oldExec }()

	root := newRootCmd()
	// Extra args after `--` should be forwarded to ssh.
	root.SetArgs([]string{"instances", "ssh", "gpu-abc", "--", "-L", "8888:localhost:8888"})
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if captured.host != "ssh.example.com" {
		t.Errorf("host: got %q, want ssh.example.com", captured.host)
	}
	if captured.port != 10042 {
		t.Errorf("port: got %d, want 10042", captured.port)
	}
	if !reflect.DeepEqual(captured.extra, []string{"-L", "8888:localhost:8888"}) {
		t.Errorf("extra args: got %v, want [-L 8888:localhost:8888]", captured.extra)
	}

	// Verify the buildSSHArgv helper produces the expected argv shape.
	// The host key is kept in this instance's own file under the config
	// directory, and the directory exists by the time ssh runs.
	wantKnownHosts := cliauth.KnownHostsPath("gpu-abc")
	if captured.knownHosts != wantKnownHosts {
		t.Errorf("known_hosts file: got %q, want %q", captured.knownHosts, wantKnownHosts)
	}
	if info, err := os.Stat(cliauth.KnownHostsDir()); err != nil || !info.IsDir() {
		t.Errorf("known_hosts directory was not created: %v", err)
	}
	argv := buildSSHArgv(captured.host, captured.port, captured.knownHosts, captured.extra)
	wantArgv := []string{
		"ssh", "-p", "10042",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + wantKnownHosts,
		"-o", "LogLevel=ERROR",
		"-o", "ServerAliveInterval=60",
		"root@ssh.example.com",
		"-L", "8888:localhost:8888",
	}
	if !reflect.DeepEqual(argv, wantArgv) {
		t.Errorf("argv mismatch:\ngot:  %v\nwant: %v", argv, wantArgv)
	}
}

// TestInstancesSSH_WaitsForRunning asserts the polling loop fires when
// status starts non-running and transitions to running. Counts API calls
// to verify polling happened.
func TestInstancesSSH_WaitsForRunning(t *testing.T) {
	var getCount int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&getCount, 1)
		status := "provisioning"
		var connection map[string]any
		if n >= 2 {
			status = "running"
			connection = map[string]any{
				"hostname": "ssh.example.com", "port": 10042,
				"ssh_command": "ssh -p 10042 root@ssh.example.com",
			}
		}
		resp := map[string]any{
			"id": "gpu-abc", "status": status, "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
		}
		if connection != nil {
			resp["connection"] = connection
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	oldExec := execSSH
	execSSH = func(host string, port int, knownHosts string, extraArgs []string) error { return nil }
	defer func() { execSSH = oldExec }()

	root := newRootCmd()
	// Short wait timeout so the test stays fast even if 5s sleep applies.
	root.SetArgs([]string{"instances", "ssh", "gpu-abc", "--wait-timeout=30s"})
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if atomic.LoadInt32(&getCount) < 2 {
		t.Errorf("expected ≥2 GetInstance calls (poll loop), got %d", getCount)
	}
}

// TestInstancesSSH_NoConnectionInfo asserts the friendly error when an
// instance is running but Connection is nil (no connection details from the supplier).
func TestInstancesSSH_NoConnectionInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "gpu-abc", "status": "running", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
			// no "connection" field
		})
	}))
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := newRootCmd()
	root.SetArgs([]string{"instances", "ssh", "gpu-abc"})
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for missing connection info")
	}
	if !strings.Contains(err.Error(), "no connection info") {
		t.Errorf("expected a no-connection-info error, got: %v", err)
	}
}

// TestInstancesSSH_TerminatedInstanceFailsFast asserts that --wait does
// NOT block forever on terminated instances; it exits with a descriptive
// error immediately.
func TestInstancesSSH_TerminatedInstanceFailsFast(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "gpu-abc", "status": "terminated", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
		})
	}))
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := newRootCmd()
	// The first GET returns "terminated"; --wait should fail fast.
	root.SetArgs([]string{"instances", "ssh", "gpu-abc", "--wait-timeout=30s"})
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for terminated instance")
	}
	if !strings.Contains(err.Error(), "terminated") || !strings.Contains(err.Error(), "cannot SSH") {
		t.Errorf("expected terminated error, got: %v", err)
	}
}

// TestBuildPrintLine_HostIsQuoted: an ordinary hostname or address prints
// unquoted; a host value holding shell syntax is quoted, so the printed line
// run through a shell is still one ssh command.
func TestBuildPrintLine_HostIsQuoted(t *testing.T) {
	const knownHosts = "/home/me/.config/gpu/known_hosts/gpu-abc"
	prefix := "ssh -p 10042 " + strings.Join(sshOptions(knownHosts), " ") + " "
	for _, tc := range []struct{ host, want string }{
		{"frp.example.com", "root@frp.example.com"},
		{"203.0.113.10", "root@203.0.113.10"},
		{"2001:db8::1", "root@2001:db8::1"},
		{"h; touch MARKER", "root@'h; touch MARKER'"},
		{"h$(touch MARKER)", "root@'h$(touch MARKER)'"},
		{"h`touch MARKER`", "root@'h`touch MARKER`'"},
		{"h' ; touch MARKER ; '", `root@'h'\'' ; touch MARKER ; '\'''`},
		{"h\ntouch MARKER", "root@'h\ntouch MARKER'"},
	} {
		if got := buildPrintLine(tc.host, 10042, knownHosts, nil); got != prefix+tc.want {
			t.Errorf("buildPrintLine(%q) = %q, want %q", tc.host, got, prefix+tc.want)
		}
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	// Run each printed line with ssh replaced by a function that prints its
	// last argument: the hostile host must arrive as that one argument, and
	// no marker file may appear.
	for _, host := range []string{"h; touch MARKER", "h$(touch MARKER)", "h`touch MARKER`", "h' ; touch MARKER ; '", "h | touch MARKER", "h && touch MARKER"} {
		dir := t.TempDir()
		script := "ssh() { for a; do last=$a; done; printf '%s' \"$last\"; }\n" + buildPrintLine(host, 10042, knownHosts, nil)
		cmd := exec.Command(bash, "-c", script)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("host %q: bash: %v", host, err)
		}
		if string(out) != "root@"+host {
			t.Errorf("host %q reached ssh as %q", host, out)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("host %q ran a command: %v", host, entries)
		}
	}
}

// sshTestServer serves one running instance whose connection block reports
// host, and points the CLI at it with a fresh config directory.
func sshTestServer(t *testing.T, host string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "gpu-abc", "status": "running", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
			"connection": map[string]any{"hostname": host, "port": 10042, "ssh_command": "ssh"},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// TestInstancesSSH_NeverDisablesHostKeyChecking: no ssh invocation the CLI
// builds turns host key checking off or throws the host key away.
func TestInstancesSSH_NeverDisablesHostKeyChecking(t *testing.T) {
	line := buildPrintLine("ssh.example.com", 22, "/tmp/kh", nil) + " " + strings.Join(buildSSHArgv("ssh.example.com", 22, "/tmp/kh", nil), " ")
	for _, bad := range []string{"StrictHostKeyChecking=no", "/dev/null"} {
		if strings.Contains(line, bad) {
			t.Errorf("ssh invocation carries %q: %s", bad, line)
		}
	}
	if !strings.Contains(line, "StrictHostKeyChecking=accept-new") || !strings.Contains(line, "UserKnownHostsFile=/tmp/kh") {
		t.Errorf("ssh invocation does not pin the host key: %s", line)
	}
}

// TestInstancesSSH_ForgetHostKey: the stored key is kept between runs and is
// removed only when --forget-host-key is passed.
func TestInstancesSSH_ForgetHostKey(t *testing.T) {
	sshTestServer(t, "ssh.example.com")
	oldExec := execSSH
	execSSH = func(host string, port int, knownHosts string, extraArgs []string) error { return nil }
	defer func() { execSSH = oldExec }()

	if err := cliauth.EnsureKnownHostsDir(); err != nil {
		t.Fatal(err)
	}
	stored := cliauth.KnownHostsPath("gpu-abc")
	other := cliauth.KnownHostsPath("gpu-other")
	for _, f := range []string{stored, other} {
		if err := os.WriteFile(f, []byte("[ssh.example.com]:10042 ssh-ed25519 AAAA\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		root := newRootCmd()
		root.SetArgs(append([]string{"instances", "ssh"}, args...))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		if err := root.Execute(); err != nil {
			t.Fatalf("execute %v: %v", args, err)
		}
	}
	run("gpu-abc")
	if _, err := os.Stat(stored); err != nil {
		t.Fatalf("a plain connect removed the stored host key: %v", err)
	}
	run("gpu-abc", "--forget-host-key")
	if _, err := os.Stat(stored); !os.IsNotExist(err) {
		t.Errorf("--forget-host-key left the stored host key in place: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("--forget-host-key touched another instance's key: %v", err)
	}
}

// TestInstancesSSH_RefusesUnusableHost: a host from the API that could be
// read as an ssh option, or that holds whitespace, never reaches ssh.
func TestInstancesSSH_RefusesUnusableHost(t *testing.T) {
	for _, host := range []string{"-oProxyCommand=touch MARKER", "-v", "host name", "host\nname", "host\x1b[2J"} {
		sshTestServer(t, host)
		called := false
		oldExec := execSSH
		execSSH = func(string, int, string, []string) error { called = true; return nil }
		root := newRootCmd()
		root.SetArgs([]string{"instances", "ssh", "gpu-abc"})
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		err := root.Execute()
		execSSH = oldExec
		if err == nil || called {
			t.Errorf("host %q: err = %v, ssh called = %v; want a refusal", host, err, called)
		}
	}
}
