package cliprint

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/apiclient"
)

func TestPlainText_DropsControlCharactersOnly(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "NAME  STATUS\nweb   running\n", "NAME  STATUS\nweb   running\n"},
		{"tabs and newlines kept", "a\tb\nc\n", "a\tb\nc\n"},
		{"non-ASCII kept", "café 日本語 Ünïcode ©\n", "café 日本語 Ünïcode ©\n"},
		{"colour sequence", "\x1b[31mred\x1b[0m\n", "[31mred[0m\n"},
		{"clear screen and title", "x\x1b[2J\x1b]0;owned\x07y\n", "x[2J]0;ownedy\n"},
		{"carriage return overwrite", "real\rfake\n", "realfake\n"},
		{"backspace, bell, DEL, NUL", "a\bb\ac\x7fd\x00e\n", "abcde\n"},
		{"C1 CSI as UTF-8", "a\u009b31mb\n", "a31mb\n"},
		{"C2 lead followed by a normal character", "a©b\n", "a©b\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := plainText(&buf)
			n, err := w.Write([]byte(tc.in))
			if err != nil || n != len(tc.in) {
				t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(tc.in))
			}
			if buf.String() != tc.want {
				t.Errorf("got %q, want %q", buf.String(), tc.want)
			}

			// The same input one byte at a time gives the same output, so a
			// character split across writes is handled.
			var split bytes.Buffer
			sw := plainText(&split)
			for i := 0; i < len(tc.in); i++ {
				if _, err := sw.Write([]byte{tc.in[i]}); err != nil {
					t.Fatal(err)
				}
			}
			if split.String() != tc.want {
				t.Errorf("byte-at-a-time got %q, want %q", split.String(), tc.want)
			}
		})
	}
}

// TestInstancesTable_ServerStringsCannotDriveTheTerminal: an instance name
// holding escape sequences prints as inert text in the table, and is
// untouched (JSON-escaped) in JSON output.
func TestInstancesTable_ServerStringsCannotDriveTheTerminal(t *testing.T) {
	name := "web\x1b[2K\x1b[1Afake-row\x1b]0;title\x07"
	items := []apiclient.Instance{{
		ID: "gpu-abc12345", Name: &name, Status: "running", GPUType: "h100_sxm",
		GPUCount: 1, Tier: "on_demand", Region: "us-east", PricePerHour: 2.5,
		CreatedAt: time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC),
	}}

	var table bytes.Buffer
	if err := Instances("table", &table, items); err != nil {
		t.Fatalf("table: %v", err)
	}
	if strings.ContainsAny(table.String(), "\x1b\x07\r") {
		t.Errorf("table output carries control characters: %q", table.String())
	}
	if !strings.Contains(table.String(), "gpu-abc12345") || !strings.Contains(table.String(), "fake-row") {
		t.Errorf("table lost its content: %q", table.String())
	}

	var js bytes.Buffer
	if err := Instances("json", &js, items); err != nil {
		t.Fatalf("json: %v", err)
	}
	if strings.ContainsAny(js.String(), "\x1b\x07") || !strings.Contains(js.String(), `\u001b`) {
		t.Errorf("JSON output should carry the name escaped and unchanged: %q", js.String())
	}
}
