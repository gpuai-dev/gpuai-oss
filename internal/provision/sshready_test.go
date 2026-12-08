package provision

import (
	"context"
	"net"
	"strconv"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// listen serves greeting to every connection and returns the port. It binds
// loopback, so tests use probeBanner, which has no loopback bypass.
func listen(t *testing.T, greeting string) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte(greeting))
			_ = c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

func TestProbeBanner(t *testing.T) {
	ctx := context.Background()
	if !probeBanner(ctx, "127.0.0.1", listen(t, "SSH-2.0-OpenSSH_9.6\r\n")) {
		t.Fatal("an SSH banner must count as ready")
	}
	if probeBanner(ctx, "127.0.0.1", listen(t, "HTTP/1.1 400 Bad Request\r\n")) {
		t.Fatal("an open port that is not SSH must not count as ready")
	}
	closed := listen(t, "")
	if probeBanner(ctx, "127.0.0.1", closed) {
		t.Fatal("a port that closes without a banner must not count as ready")
	}
}

func TestProbeSSHBanner_LoopbackPasses(t *testing.T) {
	if !ProbeSSHBanner(context.Background(), "127.0.0.1", 1) {
		t.Fatal("a loopback address cannot be probed from gpuctl and must pass")
	}
}

// TestDirectConnect_WaitsForSSH: while the endpoint does not answer the row
// stays booting, and the first tick where it answers flips it exactly once.
func TestDirectConnect_WaitsForSSH(t *testing.T) {
	store := &spyProgressStore{inst: &db.Instance{InstanceID: "gpu-direct3", Status: StateBooting}}
	e := newEngineForTest(store)
	e.directConnect = true
	answering := false
	var probed []string
	e.sshReady = func(_ context.Context, ip string, port int) bool {
		probed = append(probed, net.JoinHostPort(ip, strconv.Itoa(port)))
		return answering
	}
	status := provider.InstanceStatus{
		Status: "running",
		IP:     "192.0.2.10",
		Ports:  []provider.PortMapping{{PrivatePort: 22, PublicPort: 40022, Protocol: "tcp"}},
	}

	e.progressStatusStep(context.Background(), "gpu-direct3", status)
	store.mu.Lock()
	calls := store.setRunningCall
	store.mu.Unlock()
	if calls != 0 {
		t.Fatalf("flipped to running with SSH down: %d calls", calls)
	}

	answering = true
	e.progressStatusStep(context.Background(), "gpu-direct3", status)
	store.mu.Lock()
	calls = store.setRunningCall
	store.mu.Unlock()
	if calls != 1 {
		t.Fatalf("SetInstanceRunning called %d times once SSH answered; want 1", calls)
	}
	if len(probed) != 2 || probed[0] != "192.0.2.10:40022" {
		t.Fatalf("probed = %v; want 192.0.2.10:40022 twice", probed)
	}
}

func TestClassifyProbeAddr(t *testing.T) {
	for addr, want := range map[string]addrClass{
		"8.8.8.8":              addrPublic,
		"2606:4700:4700::1111": addrPublic,
		"127.0.0.1":            addrLoopback,
		"127.8.9.10":           addrLoopback,
		"::1":                  addrLoopback,
		"10.1.2.3":             addrPrivate,
		"172.16.0.1":           addrPrivate,
		"192.168.1.20":         addrPrivate,
		"fd00::1":              addrPrivate,
		"100.64.0.1":           addrPrivate,
		"::ffff:10.1.2.3":      addrPrivate,
		"169.254.169.254":      addrSpecial, // cloud metadata
		"fe80::1":              addrSpecial,
		"0.0.0.0":              addrSpecial,
		"::":                   addrSpecial,
		"224.0.0.1":            addrSpecial,
		"255.255.255.255":      addrSpecial,
		"192.0.2.10":           addrSpecial,
		"240.0.0.1":            addrSpecial,
		"::ffff:169.254.1.1":   addrSpecial,
	} {
		if got := classifyProbeAddr(net.ParseIP(addr)); got != want {
			t.Errorf("classifyProbeAddr(%s) = %s, want %s", addr, got, want)
		}
	}
}

// The address is the supplier's to choose, so the check must only ever
// connect where it is allowed to: public addresses, and private ones only
// when the operator said so. Everything else passes without a connection.
func TestSSHProbe_OnlyConnectsWhereAllowed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name         string
		allowPrivate bool
		addr         string
		wantDial     bool
	}{
		{"public", false, "8.8.8.8", true},
		{"public, private allowed", true, "8.8.8.8", true},
		{"loopback", false, "127.0.0.1", false},
		{"loopback, private allowed", true, "127.0.0.1", false},
		{"private", false, "10.1.2.3", false},
		{"private, allowed", true, "10.1.2.3", true},
		{"carrier-grade NAT", false, "100.64.0.1", false},
		{"carrier-grade NAT, allowed", true, "100.64.0.1", true},
		{"cloud metadata", false, "169.254.169.254", false},
		{"cloud metadata, private allowed", true, "169.254.169.254", false},
		{"IPv6 link-local, private allowed", true, "fe80::1", false},
		{"unspecified, private allowed", true, "0.0.0.0", false},
		{"IPv4-mapped metadata, private allowed", true, "::ffff:169.254.169.254", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dialed []string
			probe := newSSHProbe(tc.allowPrivate, func(_ context.Context, ip string, port int) bool {
				dialed = append(dialed, net.JoinHostPort(ip, strconv.Itoa(port)))
				return false // nothing answers
			})
			ready := probe(ctx, tc.addr, 22)
			if tc.wantDial {
				if len(dialed) != 1 {
					t.Fatalf("connected to %v, want one connection", dialed)
				}
				if ready {
					t.Error("an address that was checked and did not answer was reported ready")
				}
				return
			}
			if len(dialed) != 0 {
				t.Fatalf("connected to %v, want no connection at all", dialed)
			}
			if !ready {
				t.Error("an address that is not checked must pass, like with the check off")
			}
		})
	}
}

// A host name is judged by what it resolves to, and the connection goes to
// the resolved address.
func TestSSHProbe_HostNames(t *testing.T) {
	ctx := context.Background()
	var dialed []string
	probe := newSSHProbe(false, func(_ context.Context, ip string, _ int) bool {
		dialed = append(dialed, ip)
		return true
	})
	// "localhost" resolves to loopback: passes, no connection.
	if !probe(ctx, "localhost", 22) || len(dialed) != 0 {
		t.Errorf("localhost: connected to %v", dialed)
	}
	// A name that does not resolve is not ready, and nothing is connected to.
	if probe(ctx, "does-not-resolve.invalid", 22) || len(dialed) != 0 {
		t.Errorf("unresolvable name: reported ready or connected to %v", dialed)
	}
}

// The banner read is bounded: a peer that never sends a newline cannot make
// the probe read without limit.
func TestProbeBanner_BoundedRead(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	sent := make(chan int, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		total := 0
		chunk := make([]byte, 4096)
		for i := range chunk {
			chunk[i] = 'A'
		}
		for total < 8<<20 {
			n, err := c.Write(chunk)
			total += n
			if err != nil {
				break
			}
		}
		sent <- total
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	if probeBanner(context.Background(), "127.0.0.1", n) {
		t.Fatal("a stream with no banner was reported ready")
	}
	if total := <-sent; total >= 8<<20 {
		t.Errorf("the probe kept reading: the peer sent all %d bytes", total)
	}
}
