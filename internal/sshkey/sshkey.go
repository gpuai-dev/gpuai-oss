// Package sshkey turns a customer's SSH public key into one safe
// authorized_keys line.
//
// A stored key ends up in places where a stray newline matters: the boot
// script, supplier start commands, and supplier APIs. Every key therefore
// passes through this package twice: Parse when the customer adds it, and
// FromStored when a launch reads it back, so a value written before Parse
// existed is held to the same single-line shape.
package sshkey

import (
	"errors"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Errors returned by Parse. Each one maps to a distinct customer message.
var (
	// ErrEmpty: nothing but whitespace was sent.
	ErrEmpty = errors.New("sshkey: empty public key")
	// ErrNotSingleLine: the value holds a line break or another control
	// character, so it is more than one authorized_keys line.
	ErrNotSingleLine = errors.New("sshkey: public key must be a single line")
	// ErrInvalid: the line is not an OpenSSH public key.
	ErrInvalid = errors.New("sshkey: not an OpenSSH public key")
	// ErrOptions: the line carries authorized_keys options before the key.
	ErrOptions = errors.New("sshkey: authorized_keys options are not supported")
)

// MaxCommentLen bounds the comment kept on a canonical line.
const MaxCommentLen = 128

// Key is one validated public key.
type Key struct {
	// Line is the canonical authorized_keys line: "<type> <base64>" plus a
	// cleaned comment when the input had one. It never holds a line break.
	Line string
	// PublicKey is the parsed key, for the type check and the fingerprint.
	PublicKey ssh.PublicKey
}

// Type is the key algorithm, such as "ssh-ed25519".
func (k Key) Type() string { return k.PublicKey.Type() }

// Fingerprint is the SHA256 fingerprint shown to the customer.
func (k Key) Fingerprint() string { return ssh.FingerprintSHA256(k.PublicKey) }

// Parse validates a public key a customer is adding. The value must be exactly
// one authorized_keys line holding one key and no options; surrounding
// whitespace is ignored. The returned Line is what callers store.
func Parse(raw string) (Key, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Key{}, ErrEmpty
	}
	if hasControl(s) {
		return Key{}, ErrNotSingleLine
	}
	pk, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil {
		return Key{}, ErrInvalid
	}
	if len(options) > 0 {
		return Key{}, ErrOptions
	}
	return Key{Line: canonicalLine(pk, comment), PublicKey: pk}, nil
}

// FromStored returns the safe single-line form of a value read back from
// storage. It keeps the first key in the value, which is the one whose
// fingerprint the customer was shown, and reports in note anything it had to
// leave behind (empty when the value was already one clean line). ok is false
// when the value holds no usable key and must not be installed at all.
//
// Options on an older stored key are kept as they were, so a restriction such
// as from="..." is never silently lifted, unless they hold a control character.
func FromStored(stored string) (line, note string, ok bool) {
	s := strings.TrimSpace(stored)
	if s == "" || strings.ContainsRune(s, 0) {
		return "", "no usable key", false
	}
	// A bare carriage return ends a line here, as it does for a terminal or
	// a text editor, so nothing after one can ride along in the comment.
	pk, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.ReplaceAll(s, "\r", "\n")))
	if err != nil {
		return "", "does not parse as a public key", false
	}
	line = canonicalLine(pk, comment)
	if len(options) > 0 {
		opts := strings.Join(options, ",")
		if hasControl(opts) {
			return "", "options hold a control character", false
		}
		line = opts + " " + line
		note = "has authorized_keys options"
	}
	// Anything besides the one key line means the stored value was not a
	// single key: text before it, text after it, or a carriage return that
	// cut the line short.
	if len(strings.TrimSpace(string(rest))) > 0 || strings.ContainsAny(s, "\r\n") {
		if note != "" {
			note += "; "
		}
		note += "extra lines were not installed"
	}
	return line, note, true
}

// SingleLine reports whether line is safe to write as one authorized_keys
// line: not empty and free of line breaks and other control characters. It is
// the last check before a key is written into a script, for callers that
// cannot assume their input came through FromStored.
func SingleLine(line string) bool {
	return strings.TrimSpace(line) != "" && !hasControl(line)
}

// ShellWords returns lines as single-quoted shell words separated by spaces,
// for writing an authorized_keys file from a script as
//
//	printf '%s\n' <words> > file
//
// Inside single quotes a POSIX shell treats every character as itself, and
// the one character that could close the quotes is escaped, so key text is
// only ever an argument and never script source. A line that is not
// SingleLine is left out: with no line break in any word, the command stays
// on one script line, which is what keeps it intact through the wrappers and
// the comment stripper that process the script line by line. No lines give
// the empty string (printf then writes one empty line, an empty key file).
//
// Plain text and not base64 on purpose: suppliers cap the size of a start
// script, the script is compressed to fit, and a second encoding of key data
// that is already base64 costs room that an org with many keys does not have.
func ShellWords(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		if !SingleLine(l) {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('\'')
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(l), `'`, `'\''`))
		b.WriteByte('\'')
	}
	return b.String()
}

// ParseShellWords is the inverse of ShellWords: the lines its output installs.
// It returns nil when words is not in the form ShellWords produces.
func ParseShellWords(words string) []string {
	var lines []string
	rest := strings.TrimSpace(words)
	for rest != "" {
		if rest[0] != '\'' {
			return nil
		}
		rest = rest[1:]
		var b strings.Builder
		for {
			i := strings.IndexByte(rest, '\'')
			if i < 0 {
				return nil // no closing quote
			}
			b.WriteString(rest[:i])
			rest = rest[i+1:]
			// An escaped quote is written as: close, backslash-quote, reopen.
			if strings.HasPrefix(rest, `\''`) {
				b.WriteByte('\'')
				rest = rest[3:]
				continue
			}
			break
		}
		lines = append(lines, b.String())
		rest = strings.TrimLeft(rest, " ")
	}
	return lines
}

// canonicalLine renders "<type> <base64>[ <comment>]" from the parsed key, so
// the stored text is rebuilt from the key itself and not copied from input.
func canonicalLine(pk ssh.PublicKey, comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if c := cleanComment(comment); c != "" {
		line += " " + c
	}
	return line
}

// cleanComment keeps a comment readable while leaving nothing a shell, a YAML
// document, or a terminal could act on: letters, digits, spaces and a small
// set of punctuation. Anything else becomes an underscore.
func cleanComment(c string) string {
	c = strings.TrimSpace(c)
	if len(c) > MaxCommentLen {
		c = c[:MaxCommentLen]
	}
	var b strings.Builder
	b.Grow(len(c))
	for i := 0; i < len(c); i++ {
		ch := c[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == ' ', ch == '@', ch == '.', ch == '_', ch == '-', ch == '+', ch == '=', ch == ':', ch == '/', ch == ',':
			b.WriteByte(ch)
		default:
			b.WriteByte('_')
		}
	}
	return strings.TrimSpace(b.String())
}

// hasControl reports whether s holds a control character other than a tab
// (tabs may separate the fields of an authorized_keys line).
func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 0x20 && c != '\t') || c == 0x7f {
			return true
		}
	}
	return false
}
