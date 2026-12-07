package cliauth

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CloudAPIKeyEnv is the variable gpuctl reads the GPU.ai key from.
const CloudAPIKeyEnv = "GPUAI_CLOUD_API_KEY"

// SetEnvFileValue sets KEY=value in a dotenv file such as deploy/.env, the
// file docker compose passes to gpuctl. An existing assignment of the key is
// replaced in place and every other line is kept; otherwise the assignment is
// appended. A missing file is created.
//
// The file holds a secret afterwards, so it is always left with mode 0600,
// whatever mode it had before. The write is atomic (temp file, fsync,
// rename), so a crash never leaves a half-written file.
func SetEnvFileValue(path, key, value string) error {
	if key == "" || strings.ContainsAny(key, "= \t\r\n") {
		return fmt.Errorf("invalid variable name %q", key)
	}
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("value must be a single line")
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	line := key + "=" + value
	var out []string
	replaced := false
	if len(existing) > 0 {
		for _, l := range strings.Split(strings.TrimRight(string(existing), "\n"), "\n") {
			if isAssignmentOf(l, key) {
				if !replaced {
					out = append(out, line)
					replaced = true
				}
				continue // drop any later duplicate, so one value is in force
			}
			out = append(out, l)
		}
	}
	if !replaced {
		out = append(out, line)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".env-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(strings.Join(out, "\n") + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// isAssignmentOf reports whether a dotenv line assigns key. Commented lines
// do not count, so the "# GPUAI_CLOUD_API_KEY=" placeholder from .env.example is
// left alone.
func isAssignmentOf(line, key string) bool {
	l := strings.TrimSpace(line)
	l = strings.TrimSpace(strings.TrimPrefix(l, "export "))
	name, _, ok := strings.Cut(l, "=")
	return ok && strings.TrimSpace(name) == key
}
