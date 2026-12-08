package public

import (
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
)

// Direct-connect mode (no FRP tunnel): a running instance's connection block
// points at the supplier-reported address and mapped SSH port, never at a
// tunnel host, and is absent until the instance is running.
func TestInstanceToPublic_DirectConnect(t *testing.T) {
	ip := "192.0.2.10"
	port := 40022
	mk := func(status string, sshPort *int) *db.Instance {
		return &db.Instance{InstanceID: "gpu-d1", Status: status, UpstreamIP: &ip, SSHPort: sshPort}
	}

	out := instanceToPublic(mk("running", &port), "", "", false)
	if out.Connection == nil {
		t.Fatal("running direct-connect instance must carry connection info")
	}
	if out.Connection.Hostname != ip || out.Connection.Port != port {
		t.Fatalf("connection = %+v; want %s:%d", out.Connection, ip, port)
	}
	want := "ssh -o StrictHostKeyChecking=accept-new -o HostKeyAlias=gpu-d1 -o CheckHostIP=no -p 40022 root@192.0.2.10"
	if out.Connection.SSHCommand != want {
		t.Fatalf("ssh_command = %q; want %q", out.Connection.SSHCommand, want)
	}

	if out := instanceToPublic(mk("running", nil), "", "", false); out.Connection == nil || out.Connection.Port != 22 {
		t.Fatalf("no recorded ssh port must default to 22, got %+v", out.Connection)
	}
	if out := instanceToPublic(mk("booting", &port), "", "", false); out.Connection != nil {
		t.Fatalf("a booting instance must not expose connection info, got %+v", out.Connection)
	}
}

// The returned ssh_command never turns host key checking off, and files the
// host key under the instance id so two instances that share an address over
// time do not collide.
func TestSSHCommand_KeepsHostKeyChecking(t *testing.T) {
	for _, tc := range []struct {
		id, host string
		port     int
		want     string
	}{
		{"gpu-abcd1234", "frp.example.com", 10005, "ssh -o StrictHostKeyChecking=accept-new -o HostKeyAlias=gpu-abcd1234 -o CheckHostIP=no -p 10005 root@frp.example.com"},
		{"gpu-ffff0000", "frp.example.com", 10005, "ssh -o StrictHostKeyChecking=accept-new -o HostKeyAlias=gpu-ffff0000 -o CheckHostIP=no -p 10005 root@frp.example.com"},
		// An id that is not a plain name is never placed in the command.
		{"bad id; touch x", "192.0.2.10", 22, "ssh -o StrictHostKeyChecking=accept-new -p 22 root@192.0.2.10"},
		{"", "192.0.2.10", 22, "ssh -o StrictHostKeyChecking=accept-new -p 22 root@192.0.2.10"},
	} {
		got := sshCommand(tc.id, tc.host, tc.port)
		if got != tc.want {
			t.Errorf("sshCommand(%q) = %q, want %q", tc.id, got, tc.want)
		}
		for _, bad := range []string{"StrictHostKeyChecking=no", "/dev/null"} {
			if strings.Contains(got, bad) {
				t.Errorf("sshCommand(%q) carries %q", tc.id, bad)
			}
		}
	}
}
