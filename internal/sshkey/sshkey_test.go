package sshkey_test

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/gpuai-dev/gpuai-oss/internal/sshkey"
	"github.com/gpuai-dev/gpuai-oss/internal/sshkey/sshkeytest"
)

func TestParse_AcceptsEachFamilyAndKeepsFingerprint(t *testing.T) {
	for _, tc := range []struct{ name, line, typ, fp string }{
		{"ed25519", sshkeytest.Ed25519A, "ssh-ed25519", sshkeytest.Ed25519AFingerprint},
		{"rsa", sshkeytest.RSA, "ssh-rsa", sshkeytest.RSAFingerprint},
		{"ecdsa", sshkeytest.ECDSA, "ecdsa-sha2-nistp256", sshkeytest.ECDSAFingerprint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := sshkey.Parse(tc.line)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if k.Line != tc.line {
				t.Errorf("Line = %q, want the input unchanged %q", k.Line, tc.line)
			}
			if k.Type() != tc.typ {
				t.Errorf("Type = %q, want %q", k.Type(), tc.typ)
			}
			if k.Fingerprint() != tc.fp {
				t.Errorf("Fingerprint = %q, want %q (as ssh-keygen -l prints it)", k.Fingerprint(), tc.fp)
			}
		})
	}
}

func TestParse_Canonicalizes(t *testing.T) {
	fields := strings.Fields(sshkeytest.Ed25519A)
	body := fields[0] + " " + fields[1]
	for _, tc := range []struct{ name, in, want string }{
		{"surrounding whitespace and final newline", "  " + sshkeytest.Ed25519A + " \n", sshkeytest.Ed25519A},
		{"windows line ending at the end", sshkeytest.Ed25519A + "\r\n", sshkeytest.Ed25519A},
		{"no comment", body, body},
		{"tabs between fields", fields[0] + "\t" + fields[1] + "\tme@host", body + " me@host"},
		{"comment with spaces", body + " Work MacBook Pro", body + " Work MacBook Pro"},
		{"comment with shell characters", body + " a;b|c&d$(e)`f`'g'\"h\"", body + " a_b_c_d__e__f__g__h_"},
		{"long comment is cut", body + " " + strings.Repeat("c", 500), body + " " + strings.Repeat("c", sshkey.MaxCommentLen)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := sshkey.Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if k.Line != tc.want {
				t.Errorf("Line = %q, want %q", k.Line, tc.want)
			}
			if k.Fingerprint() != sshkeytest.Ed25519AFingerprint {
				t.Errorf("fingerprint changed: %q", k.Fingerprint())
			}
			// The canonical line parses back to itself.
			again, err := sshkey.Parse(k.Line)
			if err != nil || again.Line != k.Line {
				t.Errorf("canonical line is not stable: %q, %v", again.Line, err)
			}
		})
	}
}

func TestParse_Rejects(t *testing.T) {
	a, b := sshkeytest.Ed25519A, sshkeytest.Ed25519B
	for _, tc := range []struct {
		name string
		in   string
		want error
	}{
		{"empty", "  \n", sshkey.ErrEmpty},
		{"two keys", a + "\n" + b, sshkey.ErrNotSingleLine},
		{"key then other lines", a + "\nSSHEOF\ntouch /tmp/owned", sshkey.ErrNotSingleLine},
		{"comment line then key", "# mine\n" + a, sshkey.ErrNotSingleLine},
		{"carriage return inside", a + "\r" + b, sshkey.ErrNotSingleLine},
		{"windows line ending inside", a + "\r\n" + b, sshkey.ErrNotSingleLine},
		{"NUL byte", a + "\x00", sshkey.ErrNotSingleLine},
		{"escape character in comment", a + "\x1b[31m", sshkey.ErrNotSingleLine},
		{"command option", `command="/bin/date" ` + a, sshkey.ErrOptions},
		{"from option", `from="10.0.0.0/8" ` + a, sshkey.ErrOptions},
		{"flag option", "no-pty " + a, sshkey.ErrOptions},
		{"not a key", "hello world", sshkey.ErrInvalid},
		{"truncated key", "ssh-ed25519 AAAAC3Nza me@host", sshkey.ErrInvalid},
		{"private key header", "-----BEGIN OPENSSH " + "PRIVATE KEY-----", sshkey.ErrInvalid},
		{"type word that does not match the key", "ssh-rsa " + strings.Fields(sshkeytest.Ed25519A)[1] + " x", sshkey.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := sshkey.Parse(tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("Parse error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestFromStored(t *testing.T) {
	a, b := sshkeytest.Ed25519A, sshkeytest.Ed25519B
	for _, tc := range []struct {
		name     string
		stored   string
		wantLine string
		wantNote bool
		wantOK   bool
	}{
		{"clean line", a, a, false, true},
		{"final newline, as older rows were stored", a + "\n", a, false, true},
		{"second key is not installed", a + "\n" + b, a, true, true},
		{"lines after the key are not installed", a + "\nSSHEOF\ntouch /tmp/owned\n", a, true, true},
		{"text before the key is not installed", "SSHEOF\n" + a, a, true, true},
		{"carriage return cuts the line", a + "\rSSHEOF", a, true, true},
		{"options are kept, not lifted", `from="10.0.0.0/8" ` + a, `from="10.0.0.0/8" ` + a, true, true},
		{"not a key at all", "SSHEOF\ntouch /tmp/owned", "", true, false},
		{"empty", "", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, note, ok := sshkey.FromStored(tc.stored)
			if ok != tc.wantOK || line != tc.wantLine || (note != "") != tc.wantNote {
				t.Fatalf("FromStored = (%q, %q, %v), want line %q, note %v, ok %v", line, note, ok, tc.wantLine, tc.wantNote, tc.wantOK)
			}
			if ok {
				if !sshkey.SingleLine(line) {
					t.Fatalf("returned line is not a single line: %q", line)
				}
				// Whatever was stored, the installed line is the key whose
				// fingerprint the customer was shown, and running it through
				// again changes nothing.
				pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
				if err != nil || ssh.FingerprintSHA256(pk) != sshkeytest.Ed25519AFingerprint {
					t.Fatalf("installed line is not the stored key: %v", err)
				}
				if again, _, _ := sshkey.FromStored(line); again != line {
					t.Fatalf("FromStored is not stable: %q then %q", line, again)
				}
			}
		})
	}
}

func TestShellWords_RoundTripAndFilter(t *testing.T) {
	tricky := `command="echo 'hi' && true" ` + sshkeytest.Ed25519B
	lines := []string{sshkeytest.Ed25519A, tricky, sshkeytest.RSA}
	words := sshkey.ShellWords(lines)
	if strings.ContainsAny(words, "\r\n") {
		t.Fatalf("words span more than one line: %q", words)
	}
	if got := sshkey.ParseShellWords(words); !slices.Equal(got, lines) {
		t.Fatalf("round trip = %q, want %q", got, lines)
	}

	// A value with a line break is never written, whatever else it holds.
	bad := sshkeytest.Ed25519B + "\nSSHEOF\ntouch /tmp/owned"
	words = sshkey.ShellWords([]string{sshkeytest.Ed25519A, bad, "", "  "})
	if got := sshkey.ParseShellWords(words); !slices.Equal(got, []string{sshkeytest.Ed25519A}) {
		t.Fatalf("ShellWords kept %q, want only the clean line", got)
	}
	if sshkey.ShellWords(nil) != "" {
		t.Fatal("no lines must give no words")
	}
	for _, malformed := range []string{"abc", "'abc", "'a' b"} {
		if got := sshkey.ParseShellWords(malformed); got != nil {
			t.Errorf("ParseShellWords(%q) = %q, want nil", malformed, got)
		}
	}
}

// TestShellWords_BashPrintsEachLineVerbatim hands bash the words for lines
// full of shell syntax and checks it prints them back byte for byte, with no
// command run and nothing expanded.
func TestShellWords_BashPrintsEachLineVerbatim(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	lines := []string{
		sshkeytest.Ed25519A,
		`x' ; touch MARKER ; 'y`,
		`'; touch MARKER #`,
		"$(touch MARKER) `touch MARKER` $HOME ${PATH} \\ \" \t | & > MARKER < /dev/null",
		`''''`,
		`\'`,
		`!! * ? ~ {a,b} [x]`,
	}
	dir := t.TempDir()
	cmd := exec.Command(bash, "-c", `printf '%s\n' `+sshkey.ShellWords(lines))
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash: %v", err)
	}
	if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); !slices.Equal(got, lines) {
		t.Errorf("bash printed %q, want %q", got, lines)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a command ran: %v", entries)
	}
}
