package config

import "testing"

func TestLoad_GPUAI(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test")
	t.Setenv("REDIS_URL", "redis://test")

	// Off by default: no key, no adapter.
	t.Setenv("GPUAI_CLOUD_API_KEY", "")
	t.Setenv("GPUAI_CLOUD_API_BASE", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GPUAIAPIKey != "" || cfg.GPUAICloudAPIBase != "" {
		t.Errorf("defaults = %q / %q, want both empty", cfg.GPUAIAPIKey, cfg.GPUAICloudAPIBase)
	}

	// The key is trimmed (an env file can carry a stray space), and the base
	// loses its trailing slash.
	t.Setenv("GPUAI_CLOUD_API_KEY", "  fake-key \n")
	t.Setenv("GPUAI_CLOUD_API_BASE", "http://localhost:9099/v1/")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GPUAIAPIKey != "fake-key" {
		t.Errorf("GPUAIAPIKey = %q, want it trimmed", cfg.GPUAIAPIKey)
	}
	if cfg.GPUAICloudAPIBase != "http://localhost:9099/v1" {
		t.Errorf("GPUAICloudAPIBase = %q", cfg.GPUAICloudAPIBase)
	}

	// GPUAI_API_BASE is the address of this gpuctl for the CLI, SDKs and MCP
	// server. It must not redirect the adapter.
	t.Setenv("GPUAI_CLOUD_API_BASE", "")
	t.Setenv("GPUAI_API_BASE", "http://localhost:8080/v1")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GPUAICloudAPIBase != "" {
		t.Errorf("GPUAI_API_BASE leaked into the adapter base: %q", cfg.GPUAICloudAPIBase)
	}

	for _, bad := range []string{"not a url", "ftp://example.com/v1", "/v1"} {
		t.Setenv("GPUAI_CLOUD_API_BASE", bad)
		if _, err := Load(); err == nil {
			t.Errorf("GPUAI_CLOUD_API_BASE=%q was accepted", bad)
		}
	}
}

// GPUAI_API_KEY is the key of THIS gpuctl for the CLI, SDKs and MCP server.
// A shell that exports it must never turn on the billed adapter.
func TestLoad_GPUAI_LocalAPIKeyDoesNotEnableTheAdapter(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test")
	t.Setenv("REDIS_URL", "redis://test")
	t.Setenv("GPUAI_CLOUD_API_KEY", "")
	t.Setenv("GPUAI_API_KEY", "a-local-gpuctl-key")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GPUAIAPIKey != "" {
		t.Errorf("GPUAI_API_KEY enabled the GPU.ai adapter (key %q)", cfg.GPUAIAPIKey)
	}
}

func TestLoad_GPUAI_AutoTerminateHours(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test")
	t.Setenv("REDIS_URL", "redis://test")
	t.Setenv("GPUAI_CLOUD_AUTO_TERMINATE_HOURS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GPUAICloudAutoTerminateHours != 0 {
		t.Errorf("default = %d, want 0 (no limit)", cfg.GPUAICloudAutoTerminateHours)
	}
	t.Setenv("GPUAI_CLOUD_AUTO_TERMINATE_HOURS", " 24 ")
	if cfg, err = Load(); err != nil || cfg.GPUAICloudAutoTerminateHours != 24 {
		t.Errorf("24 -> %d, %v", cfg.GPUAICloudAutoTerminateHours, err)
	}
	// A bad value is refused at startup, never read as "no limit".
	for _, bad := range []string{"-1", "721", "8h", "1.5"} {
		t.Setenv("GPUAI_CLOUD_AUTO_TERMINATE_HOURS", bad)
		if _, err := Load(); err == nil {
			t.Errorf("GPUAI_CLOUD_AUTO_TERMINATE_HOURS=%q was accepted", bad)
		}
	}
}
