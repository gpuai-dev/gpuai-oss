package public

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gpuai-dev/gpuai-oss/internal/availability"
)

// TestMergePricingOffers_BilledStaysSeparate checks that free and billed
// capacity for one SKU never merge. If they did, the cheaper price and the
// summed stock would hide which launches cost real money.
func TestMergePricingOffers_BilledStaysSeparate(t *testing.T) {
	free := siblingOffer("free-row", 0.35, 8, 32, 4)
	billed := siblingOffer("billed-row", 0.30, 16, 64, 2)
	billed.Billed = true

	rows := mergePricingOffers([]availability.AvailableOffering{free, billed}, false)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want the free and the billed row kept apart: %+v", len(rows), rows)
	}
	byPin := map[string]Pricing{}
	for _, r := range rows {
		byPin[r.OfferingID] = r
	}
	if r := byPin["free-row"]; r.Billed || r.PricePerHour != 0.35 || r.Available != 4 {
		t.Errorf("free row = %+v", r)
	}
	if r := byPin["billed-row"]; !r.Billed || r.PricePerHour != 0.30 || r.Available != 2 {
		t.Errorf("billed row = %+v", r)
	}
	// Distinct cursor keys, so pagination cannot drop one of the two, and the
	// free row's key is what it was before the field existed.
	if pricingCursorKey(byPin["free-row"]) == pricingCursorKey(byPin["billed-row"]) {
		t.Error("free and billed rows share a cursor key")
	}
	sameFree := byPin["free-row"]
	sameFree.PricePerHour = byPin["billed-row"].PricePerHour
	if got := pricingCursorKey(byPin["billed-row"]); got != pricingCursorKey(sameFree)+"|billed" {
		t.Errorf("billed cursor key = %q, want the free key plus a suffix", got)
	}
}

// TestPricingJSON_BilledIsAnAttribute checks the wire shape: a boolean named
// billed, and nothing that names a supplier.
func TestPricingJSON_BilledIsAnAttribute(t *testing.T) {
	raw, err := json.Marshal(Pricing{GPUType: "rtx_4090", GPUCount: 1, Billed: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["billed"].(bool); !ok || !v {
		t.Fatalf("billed = %v, want true: %s", m["billed"], raw)
	}
	if s := strings.ToLower(string(raw)); strings.Contains(s, "gpuai") || strings.Contains(s, "provider") || strings.Contains(s, "supplier") {
		t.Errorf("pricing JSON names a supplier: %s", raw)
	}
}
