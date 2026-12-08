package provision

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/imageref"
)

const sshReadyProbeTimeout = 3 * time.Second

// ProbeSSHBanner reports whether ip:port answers with an SSH protocol banner.
// An open port alone is not enough: a supplier's proxy can accept connections
// long before sshd is up behind it.
//
// It is NewSSHProbe(false): addresses inside private networks are not
// connected to.
func ProbeSSHBanner(ctx context.Context, ip string, port int) bool {
	return defaultSSHProbe(ctx, ip, port)
}

var defaultSSHProbe = NewSSHProbe(false)

// NewSSHProbe returns the direct-connect readiness check: does the address a
// supplier reported for an instance answer with an SSH banner.
//
// The address comes from the supplier's API, and this server connects to it
// from its own network, so the supplier chooses where this server connects. A
// supplier that reports an address inside this server's network could use the
// check to find out what answers there. The probe therefore only connects to
// public addresses:
//
//   - A public address is connected to and must present an SSH banner.
//   - A loopback address always passes without a connection. It only means
//     something on the supplier's own host (the local mock supplier), and
//     that supplier waits for sshd itself.
//   - A private-network address (RFC 1918, unique local IPv6, carrier-grade
//     NAT) is connected to only when allowPrivate is true, which an operator
//     sets when instances really are on a private network this server can
//     reach (GPUCTL_DIRECT_SSH_CHECK_PRIVATE). Otherwise it passes without a
//     connection, the same as with the check turned off.
//   - Link-local addresses (where cloud metadata services live) and every
//     other special range are never connected to, and pass.
//
// "Passes" means the instance is reported running on the supplier's word. A
// host name is resolved first and judged by the addresses it resolves to; the
// connection then goes to the resolved address, so the answer cannot change
// between the check and the connection.
func NewSSHProbe(allowPrivate bool) func(ctx context.Context, ip string, port int) bool {
	return newSSHProbe(allowPrivate, probeBanner)
}

// newSSHProbe is NewSSHProbe with the connecting half injected, so tests can
// see exactly which addresses would be connected to.
func newSSHProbe(allowPrivate bool, banner func(ctx context.Context, ip string, port int) bool) func(ctx context.Context, ip string, port int) bool {
	var skipLogged sync.Map // address class -> logged once
	return func(ctx context.Context, host string, port int) bool {
		target, class := resolveProbeTarget(ctx, host)
		switch class {
		case addrPublic:
			return banner(ctx, target, port)
		case addrPrivate:
			if allowPrivate {
				return banner(ctx, target, port)
			}
		case addrUnresolved:
			return false // not an address yet; try again on the next tick
		}
		if _, seen := skipLogged.LoadOrStore(class, true); !seen && class != addrLoopback {
			slog.Info("direct connect: the SSH check does not connect to this kind of address; "+
				"instances on it are reported running without the check",
				slog.String("address_class", string(class)),
				slog.String("to_check_private_addresses", "set GPUCTL_DIRECT_SSH_CHECK_PRIVATE=true"))
		}
		return true
	}
}

type addrClass string

const (
	addrPublic     addrClass = "public"
	addrLoopback   addrClass = "loopback"
	addrPrivate    addrClass = "private"
	addrSpecial    addrClass = "special"
	addrUnresolved addrClass = "unresolved"
)

// cgnat is the carrier-grade NAT range, used like a private range by some
// networks.
var cgnat = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n
}()

// classifyProbeAddr sorts an address into the classes NewSSHProbe acts on.
func classifyProbeAddr(ip net.IP) addrClass {
	switch {
	case ip.IsLoopback():
		return addrLoopback
	case ip.IsPrivate(), cgnat.Contains(ip):
		return addrPrivate
	case imageref.DisallowedRegistryIP(ip):
		// Unspecified, link-local, multicast, broadcast, documentation and
		// reserved ranges.
		return addrSpecial
	default:
		return addrPublic
	}
}

// resolveProbeTarget turns the supplier-reported host into the literal
// address to connect to and its class. A host name is resolved here; if any
// address it resolves to is not public, the whole name takes the most
// restricted class among them, so a name cannot smuggle in a private address
// next to a public one.
func resolveProbeTarget(ctx context.Context, host string) (string, addrClass) {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), classifyProbeAddr(ip)
	}
	ctx, cancel := context.WithTimeout(ctx, sshReadyProbeTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return "", addrUnresolved
	}
	target, class := "", addrPublic
	rank := map[addrClass]int{addrPublic: 0, addrLoopback: 1, addrPrivate: 2, addrSpecial: 3}
	for _, a := range addrs {
		c := classifyProbeAddr(a.IP)
		if target == "" || rank[c] > rank[class] {
			target, class = a.IP.String(), c
		}
	}
	return target, class
}

func probeBanner(ctx context.Context, ip string, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, sshReadyProbeTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	}
	// The banner is read through a bounded reader: the peer is whatever the
	// supplier pointed at, and it must not be able to make this read grow.
	line, err := bufio.NewReader(&limitedConnReader{conn: conn, left: 512}).ReadString('\n')
	return err == nil && strings.HasPrefix(line, "SSH-")
}

// limitedConnReader reads at most left bytes from conn.
type limitedConnReader struct {
	conn net.Conn
	left int
}

func (l *limitedConnReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, net.ErrClosed
	}
	if len(p) > l.left {
		p = p[:l.left]
	}
	n, err := l.conn.Read(p)
	l.left -= n
	return n, err
}
