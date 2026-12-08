package tunnel

import (
	"os"
	"regexp"
	"testing"
)

// The frpc release the bootstrap installs on instances and the frps this
// server embeds must be the same version. A dependency update that moves one
// without the other fails here.
func TestFRPVersionMatchesGoMod(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	m := regexp.MustCompile(`(?m)^\s*github\.com/fatedier/frp v(\S+)`).FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod does not require github.com/fatedier/frp")
	}
	if got := string(m[1]); got != FRPVersion {
		t.Errorf("go.mod embeds frp %s but the bootstrap installs frpc %s; update FRPVersion and FRPCSHA256 in types.go to match", got, FRPVersion)
	}
}
