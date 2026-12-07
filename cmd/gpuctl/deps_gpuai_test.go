package main

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/config"
	"github.com/gpuai-dev/gpuai-oss/internal/provider"
)

// captureDefaultLog routes the default logger into a buffer for the test.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestRegisterGPUAI_InertWithoutKey(t *testing.T) {
	logs := captureDefaultLog(t)
	reg := provider.NewRegistry()
	if registerGPUAI(reg, &config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil))) {
		t.Fatal("registered with no GPUAI_CLOUD_API_KEY")
	}
	if names := reg.Names(); len(names) != 0 {
		t.Errorf("registry = %v, want it untouched", names)
	}
	if logs.Len() != 0 {
		t.Errorf("no key must mean no log output, got:\n%s", logs.String())
	}
}

func TestRegisterGPUAI_WithKey(t *testing.T) {
	logs := captureDefaultLog(t)
	reg := provider.NewRegistry()
	cfg := &config.Config{GPUAIAPIKey: "fake-key-for-registration-test", GPUAICloudAPIBase: "http://127.0.0.1:9/v1"}
	if !registerGPUAI(reg, cfg, slog.Default()) {
		t.Fatal("not registered with a key set")
	}
	p, ok := reg.Get("gpuai")
	if !ok {
		t.Fatalf("registry = %v, want gpuai", reg.Names())
	}
	if !provider.Billed(p.Name()) {
		t.Error("the registered adapter is not classified as billed")
	}
	out := logs.String()
	if strings.Contains(out, cfg.GPUAIAPIKey) {
		t.Errorf("the API key was logged:\n%s", out)
	}
	if !strings.Contains(out, "charged to your GPU.ai balance") {
		t.Errorf("startup log does not say launches are billed:\n%s", out)
	}
	// With no runtime limit the log says what a lost database would cost and
	// names the setting that bounds it.
	if !strings.Contains(out, "keep running and billing") || !strings.Contains(out, "GPUAI_CLOUD_AUTO_TERMINATE_HOURS") {
		t.Errorf("startup log does not warn about machines outliving this server's state:\n%s", out)
	}
}

func TestRegisterGPUAI_WithRuntimeLimit(t *testing.T) {
	logs := captureDefaultLog(t)
	cfg := &config.Config{GPUAIAPIKey: "fake-key-for-registration-test", GPUAICloudAutoTerminateHours: 12}
	if !registerGPUAI(provider.NewRegistry(), cfg, slog.Default()) {
		t.Fatal("not registered with a key set")
	}
	out := logs.String()
	if !strings.Contains(out, "auto_terminate_hours=12") || strings.Contains(out, "keep running and billing") {
		t.Errorf("startup log with a runtime limit:\n%s", out)
	}
}

func TestRegisterGPUAI_OffWithTunnel(t *testing.T) {
	logs := captureDefaultLog(t)
	reg := provider.NewRegistry()
	cfg := &config.Config{GPUAIAPIKey: "fake-key-for-registration-test", FRPToken: "tunnel-on"}
	if registerGPUAI(reg, cfg, slog.Default()) {
		t.Fatal("registered although the FRP tunnel is on")
	}
	if len(reg.Names()) != 0 {
		t.Errorf("registry = %v, want empty", reg.Names())
	}
	if !strings.Contains(logs.String(), "FRP") || strings.Contains(logs.String(), cfg.GPUAIAPIKey) {
		t.Errorf("want a warning that names the tunnel and not the key:\n%s", logs.String())
	}
}
