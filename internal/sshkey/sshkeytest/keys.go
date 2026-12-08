// Package sshkeytest holds real SSH public keys for tests. Stored keys are
// parsed before they are installed, so a made-up string such as
// "ssh-ed25519 AAAA test" is left out of a launch; fixtures need keys that
// parse. No private half of any key here was kept.
package sshkeytest

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Fixed public keys, one per accepted family, in canonical form.
const (
	Ed25519A = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGwJjPr849BQJtpBC77p2NJsHRHJcxvFqJ56xSElWNaW alice@laptop"
	Ed25519B = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIARwiKprEyrbeFFEqwDJF11JmZasfuXvzq+TC7KwPsht bob@desktop"
	RSA      = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQDcksvCwdhggHr0UBVTpemfVG2FmjT/UKqYh4Ysi8KSkB5W7bRI2oWfmfVnzHO0lxsBjs2kNnRszdq/uvSDk6/cvqxH2wsj2Dvh7tpXu4Wsz6o0erdXFqJ1UWCX7YnJT5bqzfkZAKg1TL/sCQPuhOlDFBnzVzgetXOx8eoovclnjGwUzzffZ++ULJzmJ+6/RMGSlLx/4RUos9RJ9sGtEQE+eJEmqvKbyrczqx9BQo32Hz3jiGI2pfXM4oO9vWcI/xkIm30CrMfrJLo3CY+zc17pbAkAz0RtMHPWoFxDCkbhqErhZ+KW3lkpejlcgP6OhLeD53WkWFSWnf1fKr5YbzAv carol@rsa"
	ECDSA    = "ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBKB1okXHTzK7AqOKm60I2d9Q2a/rEBwHpRWmF1UsmV7NnjkK7EZaCzwphZfYlZxkkuImIijfKNtcbtZbfPJcxcQ= dave@ecdsa"

	// Fingerprints of the fixed keys, as ssh-keygen -l prints them.
	Ed25519AFingerprint = "SHA256:/BY06UwU1dbVCuhmCZc7XKRyemEWoPL4m2a9ms9T7GQ"
	RSAFingerprint      = "SHA256:Bmzwdvgc/dYWUHJiDCDfQWYFyVJ+XM44v7neiJ3hEvo"
	ECDSAFingerprint    = "SHA256:SSuoA8S0VhKKK3dKIcmPynhNCAigb4cyW7CasmG3Z6Y"
)

// For returns the same valid ed25519 public key line every time it is called
// with the same name, with the name as its comment. Tests that need several
// distinct keys, or need to predict the line a fixture resolves to, use it.
func For(name string) string {
	seed := sha256.Sum256([]byte("sshkeytest:" + name))
	pub := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		panic("sshkeytest: encode key: " + err.Error())
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + name
}

// New returns a fresh ed25519 public key line with the given comment, for
// tests that need several distinct keys.
func New(tb testing.TB, comment string) string {
	tb.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatalf("sshkeytest: generate key: %v", err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		tb.Fatalf("sshkeytest: encode key: %v", err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
	if comment != "" {
		line += " " + comment
	}
	return line
}
