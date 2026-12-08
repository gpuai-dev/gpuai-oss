package cliauth

import (
	"errors"
	"testing"
)

func TestCheckAPIBase(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		base, tokenSrc, baseS string
		allowInsecure         string
		ok                    bool
	}{
		{"https anywhere", "https://gpu.example.com/v1", "env", "env", "", true},
		{"http to localhost", "http://localhost:8080/v1", "env", "env", "", true},
		{"http to loopback IPv4", "http://127.0.0.1:8080/v1", "config", "config", "", true},
		{"http to loopback IPv6", "http://[::1]:8080/v1", "env", "flag", "", true},
		{"http to another host", "http://gpu.example.com/v1", "env", "env", "", false},
		{"http to a LAN address", "http://192.168.1.20:8080/v1", "config", "config", "", false},
		{"http to a name that only looks local", "http://localhost.example.com/v1", "env", "env", "", false},
		{"http to another host, allowed", "http://192.168.1.20:8080/v1", "config", "config", "1", true},
		{"http to another host, allow set to false", "http://192.168.1.20:8080/v1", "config", "config", "false", false},
		{"not http", "ftp://gpu.example.com/v1", "env", "env", "", false},
		{"no scheme", "gpu.example.com/v1", "env", "env", "", false},
		{"empty", "", "env", "env", "", false},
		{"env key, default base", DefaultAPIBase, "env", "default", "", false},
		{"env key, same address named explicitly", DefaultAPIBase, "env", "env", "", true},
		{"env key, flag", DefaultAPIBase, "env", "flag", "", true},
		{"stored key, default base", DefaultAPIBase, "config", "default", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(AllowInsecureHTTPEnv, tc.allowInsecure)
			err := CheckAPIBase(tc.base, tc.tokenSrc, tc.baseS)
			if (err == nil) != tc.ok {
				t.Errorf("CheckAPIBase = %v, want ok=%v", err, tc.ok)
			}
		})
	}
	if err := CheckAPIBase(DefaultAPIBase, "env", "default"); !errors.Is(err, ErrKeyWithoutBase) {
		t.Errorf("env key with the default base: %v, want ErrKeyWithoutBase", err)
	}
}
