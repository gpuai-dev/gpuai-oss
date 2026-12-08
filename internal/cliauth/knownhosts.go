package cliauth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// knownHostsName is the shape of an instance id that is used as a file name
// as it is. Anything else is replaced by a hash of the id.
var knownHostsName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// KnownHostsDir is the directory that holds one known_hosts file per
// instance, next to credentials.json.
func KnownHostsDir() string {
	return filepath.Join(filepath.Dir(CredentialsPath()), "known_hosts")
}

// KnownHostsPath returns the known_hosts file `gpu instances ssh` uses for
// one instance. Each instance gets its own file because instances share
// addresses over time: a tunnel port or a supplier address is handed to a new
// machine after the old one is gone, and a shared file would then report a
// changed host key for a machine that is simply a different one.
func KnownHostsPath(instanceID string) string {
	name := instanceID
	if !knownHostsName.MatchString(name) {
		sum := sha256.Sum256([]byte(instanceID))
		name = "id-" + hex.EncodeToString(sum[:16])
	}
	return filepath.Join(KnownHostsDir(), name)
}

// EnsureKnownHostsDir creates the known_hosts directory (mode 0700) so ssh
// can write an instance's file on first connect.
func EnsureKnownHostsDir() error {
	dir := KnownHostsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	return nil
}

// ForgetKnownHost removes the stored host key for one instance. A missing
// file is not an error.
func ForgetKnownHost(instanceID string) error {
	err := os.Remove(KnownHostsPath(instanceID))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
