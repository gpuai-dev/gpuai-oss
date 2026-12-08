package cliauth

import "testing"

func TestSafeBrowserURL(t *testing.T) {
	for _, ok := range []string{
		"https://gpu.ai/device?code=ABCD-EFGH",
		"http://localhost:3000/device?code=ABCD-EFGH",
		"https://gpu-abc12345.apps.example.com",
		"https://gpu-abc12345-term.apps.example.com/",
		"https://example.com/c/pay/cs_test_a1B2#fidkdWxOYHwnPyd1blpxYHZxWjA0",
		"https://example.com/hosted?a=acct_1&b=pi_1&c=src_1",
		"https://github.com/gpuai-dev/gpuai-oss",
		"HTTPS://GPU.AI/x",
		"http://[::1]:8080/device",
	} {
		if err := SafeBrowserURL(ok); err != nil {
			t.Errorf("SafeBrowserURL(%q) = %v, want accepted", ok, err)
		}
	}
	for _, bad := range []string{
		"",
		"-a Calculator",
		"--version",
		"-ahttps://gpu.ai",
		"file:///etc/passwd",
		"/Applications/Calculator.app",
		"C:\\Windows\\System32\\calc.exe",
		"javascript:alert(1)",
		"ssh://root@host",
		"smb://host/share",
		"x-apple.systempreferences:com.apple.preference",
		"gpu.ai/device",
		"//gpu.ai/device",
		"https://",
		"https:///path",
		"https://gpu.ai/a b",
		"https://gpu.ai/\nfile:///etc/passwd",
		"https://gpu.ai/\x1b[2J",
		" https://gpu.ai",
		"https://gpu.ai\t",
	} {
		if err := SafeBrowserURL(bad); err == nil {
			t.Errorf("SafeBrowserURL(%q) accepted, want refused", bad)
		}
	}
}
