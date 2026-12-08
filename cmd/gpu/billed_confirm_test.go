package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/apiclient"
)

// billedCatalog has a free row and a billed row for rtx_4090, plus a billed
// row for a100_80gb.
var billedCatalog = []map[string]any{
	{"gpu_type": "rtx_4090", "gpu_count": 1, "region": "local", "tier": "on_demand",
		"price_per_hour": 0.35, "available": 4, "billed": false, "offering_id": "free-4090"},
	{"gpu_type": "rtx_4090", "gpu_count": 1, "region": "us-east", "tier": "on_demand",
		"price_per_hour": 0.44, "available": 2, "billed": true, "offering_id": "paid-4090"},
	{"gpu_type": "a100_80gb", "gpu_count": 1, "region": "us-east", "tier": "on_demand",
		"price_per_hour": 1.6, "available": 1, "billed": true, "offering_id": "paid-a100"},
	{"gpu_type": "a100_80gb", "gpu_count": 1, "region": "eu-west", "tier": "on_demand",
		"price_per_hour": 1.9, "available": 1, "billed": true, "offering_id": "paid-a100-eu"},
}

// pricingDown makes the fake server answer GET /pricing with a 500.
var pricingDown bool

// runCreate runs `gpu instances create` against a fake server and reports
// whether a create request reached it.
func runCreate(t *testing.T, stdin io.Reader, interactive bool, args ...string) (created bool, stderr string, err error) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/pricing", func(w http.ResponseWriter, r *http.Request) {
		if pricingDown {
			http.Error(w, `{"title":"Internal Server Error","status":500,"code":"internal_error"}`, http.StatusInternalServerError)
			return
		}
		gt, region := r.URL.Query().Get("gpu_type"), r.URL.Query().Get("region")
		var rows []map[string]any
		for _, row := range billedCatalog {
			if (gt == "" || row["gpu_type"] == gt) && (region == "" || row["region"] == region) {
				rows = append(rows, row)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": rows, "next_cursor": nil})
	})
	mux.HandleFunc("/instances", func(w http.ResponseWriter, r *http.Request) {
		created = true
		w.Header().Set("Operation-Id", "op-1")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-1", "kind": "instance.create", "state": "pending",
			"created_at": "2026-08-05T00:00:00Z", "updated_at": "2026-08-05T00:00:00Z"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("GPUAI_API_KEY", "gpuai_test_key")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prev := isInteractive
	isInteractive = func(io.Reader) bool { return interactive }
	defer func() { isInteractive = prev }()

	root := newRootCmd()
	root.SetArgs(append([]string{"instances", "create", "--wait-timeout", "0", "--output", "json"}, args...))
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(errOut)
	if stdin != nil {
		root.SetIn(stdin)
	}
	err = root.Execute()
	return created, errOut.String(), err
}

func TestInstancesCreate_BilledNeedsConfirmation(t *testing.T) {
	t.Run("non-interactive without --yes is refused before anything is created", func(t *testing.T) {
		created, stderr, err := runCreate(t, strings.NewReader(""), false, "-t", "a100_80gb")
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("err = %v, want a refusal naming --yes", err)
		}
		if created {
			t.Fatal("a billed instance was created without confirmation")
		}
		// The default cap is the cheapest row, so only that row can be placed.
		if !strings.Contains(stderr, "$1.6/hr") || !strings.Contains(stderr, "billed") {
			t.Errorf("the hourly price was not shown:\n%s", stderr)
		}
	})
	t.Run("--yes confirms", func(t *testing.T) {
		created, stderr, err := runCreate(t, nil, false, "-t", "a100_80gb", "--yes")
		if err != nil || !created {
			t.Fatalf("created = %v, err = %v\n%s", created, err, stderr)
		}
		if !strings.Contains(stderr, "$1.6/hr") {
			t.Errorf("--yes must still show the price:\n%s", stderr)
		}
	})
	t.Run("uncapped launch shows the price range", func(t *testing.T) {
		_, stderr, _ := runCreate(t, strings.NewReader(""), false, "-t", "a100_80gb", "--max-price", "0")
		if !strings.Contains(stderr, "$1.6 to $1.9/hr") {
			t.Errorf("want the range of billed prices:\n%s", stderr)
		}
	})
	t.Run("prompt accepts y", func(t *testing.T) {
		created, stderr, err := runCreate(t, strings.NewReader("y\n"), true, "-t", "a100_80gb")
		if err != nil || !created {
			t.Fatalf("created = %v, err = %v\n%s", created, err, stderr)
		}
		if !strings.Contains(stderr, "[y/N]") {
			t.Errorf("no prompt shown:\n%s", stderr)
		}
	})
	t.Run("prompt declines by default", func(t *testing.T) {
		for _, answer := range []string{"\n", "n\n", ""} {
			created, _, err := runCreate(t, strings.NewReader(answer), true, "-t", "a100_80gb")
			if err == nil || created {
				t.Errorf("answer %q: created = %v, err = %v; want a cancelled launch", answer, created, err)
			}
		}
	})
}

func TestInstancesCreate_FreeCapacityIsNotAsked(t *testing.T) {
	// The free row is cheaper, so the default cap excludes the billed one.
	created, stderr, err := runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090")
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v\n%s", created, err, stderr)
	}
	if strings.Contains(stderr, "billed") {
		t.Errorf("a launch that can only land on free capacity mentioned billing:\n%s", stderr)
	}
}

func TestInstancesCreate_BilledWhenItCanLandOnBilled(t *testing.T) {
	// Uncapped: both the free and the billed row can be placed.
	created, stderr, err := runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090", "--max-price", "0")
	if err == nil || created {
		t.Fatalf("created = %v, err = %v; want confirmation required", created, err)
	}
	if !strings.Contains(stderr, "Free capacity also matches") {
		t.Errorf("want the note that free capacity also matches:\n%s", stderr)
	}
	// Region filter leaves only the billed row.
	created, _, err = runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090", "--region", "us-east")
	if err == nil || created {
		t.Fatalf("created = %v, err = %v; want confirmation required", created, err)
	}
}

func TestInstancesCreate_PinDecidesBilling(t *testing.T) {
	created, stderr, err := runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090", "--offering-id", "free-4090")
	if err != nil || !created {
		t.Fatalf("pinned free row: created = %v, err = %v\n%s", created, err, stderr)
	}
	created, _, err = runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090", "--offering-id", "paid-4090")
	if err == nil || created {
		t.Fatalf("pinned billed row: created = %v, err = %v; want confirmation required", created, err)
	}
	// A pin that is not listed cannot be classified, so it is treated as
	// billed when billed capacity matches.
	created, _, err = runCreate(t, strings.NewReader(""), false, "-t", "rtx_4090", "--offering-id", "unknown")
	if err == nil || created {
		t.Fatalf("unknown pin: created = %v, err = %v; want confirmation required", created, err)
	}
}

func TestBilledCandidates(t *testing.T) {
	rows := []apiclient.PricingRow{
		{GPUType: "x", GPUCount: 1, PricePerHour: 1, Available: 1, Billed: true},
		{GPUType: "x", GPUCount: 1, PricePerHour: 2, Available: 0, Billed: true},
		{GPUType: "x", GPUCount: 4, PricePerHour: 5, Available: 1, Billed: true},
		{GPUType: "x", GPUCount: 1, PricePerHour: 0.5, Available: 1},
	}
	capAt := func(v float64) *float64 { return &v }
	billed, free := billedCandidates(rows, billedLaunch{gpuCount: 1})
	if len(billed) != 2 || !free {
		t.Errorf("uncapped: billed = %d, free = %v; want 2 (in stock, large enough) and true", len(billed), free)
	}
	billed, free = billedCandidates(rows, billedLaunch{gpuCount: 1, cap: capAt(0.5)})
	if len(billed) != 0 || !free {
		t.Errorf("capped below billed rows: billed = %d, free = %v; want 0 and true", len(billed), free)
	}
	billed, _ = billedCandidates(rows, billedLaunch{gpuCount: 2})
	if len(billed) != 1 || billed[0].GPUCount != 4 {
		t.Errorf("count 2: billed = %+v, want only the 4-GPU row", billed)
	}
}

// When prices cannot be read the CLI cannot tell whether a launch is billed,
// so it must not create anything without an explicit yes.
func TestInstancesCreate_UnreadablePricingNeedsConfirmation(t *testing.T) {
	pricingDown = true
	defer func() { pricingDown = false }()

	t.Run("non-interactive without --yes is refused before anything is created", func(t *testing.T) {
		created, stderr, err := runCreate(t, strings.NewReader(""), false, "-t", "a100_80gb")
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("err = %v, want a refusal naming --yes", err)
		}
		if created {
			t.Fatal("an instance was created although its price could not be read")
		}
		if !strings.Contains(stderr, "Could not read prices") || !strings.Contains(stderr, "may rent a real GPU") {
			t.Errorf("the reason was not explained:\n%s", stderr)
		}
	})
	t.Run("a pinned launch is refused too", func(t *testing.T) {
		created, _, err := runCreate(t, strings.NewReader(""), false, "-t", "a100_80gb", "--offering-id", "paid-a100")
		if err == nil || created {
			t.Fatalf("created = %v, err = %v; want a refusal", created, err)
		}
	})
	t.Run("--yes launches", func(t *testing.T) {
		created, stderr, err := runCreate(t, nil, false, "-t", "a100_80gb", "--yes")
		if err != nil || !created {
			t.Fatalf("created = %v, err = %v\n%s", created, err, stderr)
		}
		if !strings.Contains(stderr, "Could not read prices") {
			t.Errorf("--yes must still say the price was not read:\n%s", stderr)
		}
	})
	t.Run("prompt accepts y", func(t *testing.T) {
		created, stderr, err := runCreate(t, strings.NewReader("y\n"), true, "-t", "a100_80gb")
		if err != nil || !created {
			t.Fatalf("created = %v, err = %v\n%s", created, err, stderr)
		}
		if !strings.Contains(stderr, "Launch without seeing the price? [y/N]") {
			t.Errorf("no prompt shown:\n%s", stderr)
		}
	})
	t.Run("prompt declines by default", func(t *testing.T) {
		for _, answer := range []string{"\n", "n\n", ""} {
			created, _, err := runCreate(t, strings.NewReader(answer), true, "-t", "a100_80gb")
			if err == nil || created {
				t.Errorf("answer %q: created = %v, err = %v; want a cancelled launch", answer, created, err)
			}
		}
	})
}
