package schema

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestPropertyDecodeStrictJSON(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261220, 1))

	type doc struct {
		Status string         `json:"status"`
		Count  int            `json:"count"`
		Nested map[string]int `json:"nested"`
	}

	// Property 1: null is always rejected for struct targets.
	if err := DecodeStrictJSON([]byte("null"), &doc{}); err == nil {
		t.Fatal("expected null to be rejected for struct target")
	}

	for iter := range 250 {
		// Valid round-trip.
		d := doc{
			Status: fmt.Sprintf("s_%d", rng.IntN(1000)),
			Count:  rng.IntN(10000),
			Nested: map[string]int{
				"alpha": rng.IntN(100),
				"beta":  rng.IntN(100),
			},
		}
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var out doc
		if err := DecodeStrictJSON(raw, &out); err != nil {
			t.Fatalf("iter %d: valid JSON rejected: %v\nraw=%s", iter, err, raw)
		}
		if out.Status != d.Status || out.Count != d.Count || out.Nested["alpha"] != d.Nested["alpha"] {
			t.Fatalf("iter %d: round-trip mismatch: got %+v want %+v", iter, out, d)
		}

		// Property 2: exact duplicate key at top level or nested is always rejected.
		dupTop := fmt.Sprintf(`{"status":%q,"status":%q,"count":%d,"nested":{"a":1}}`, d.Status, d.Status, d.Count)
		if err := DecodeStrictJSON([]byte(dupTop), &doc{}); err == nil {
			t.Fatalf("iter %d: top-level duplicate key accepted: %s", iter, dupTop)
		}
		dupNested := fmt.Sprintf(`{"status":%q,"count":%d,"nested":{"a":1,"a":2}}`, d.Status, d.Count)
		if err := DecodeStrictJSON([]byte(dupNested), &doc{}); err == nil {
			t.Fatalf("iter %d: nested duplicate key accepted: %s", iter, dupNested)
		}

		// Property 3: ASCII case-colliding keys are always rejected.
		caseColl := fmt.Sprintf(`{"status":%q,"Status":"smuggled","count":%d,"nested":{"a":1}}`, d.Status, d.Count)
		if err := DecodeStrictJSON([]byte(caseColl), &doc{}); err == nil {
			t.Fatalf("iter %d: case-colliding key accepted: %s", iter, caseColl)
		}

		// Property 4: trailing non-whitespace tokens are always rejected.
		trailing := []string{"{}", " 1", " null", " true", " garbage"}[rng.IntN(5)]
		if err := DecodeStrictJSON(append(raw, trailing...), &doc{}); err == nil {
			t.Fatalf("iter %d: trailing content %q accepted", iter, trailing)
		}

		// Property 5: unknown fields are always rejected.
		unknown := fmt.Sprintf(`{"status":%q,"count":%d,"extra_%d":1}`, d.Status, d.Count, rng.IntN(100))
		if err := DecodeStrictJSON([]byte(unknown), &doc{}); err == nil {
			t.Fatalf("iter %d: unknown field accepted: %s", iter, unknown)
		}
	}
}

func TestPropertyCaseCollisionAcrossAllSchemaValidators(t *testing.T) {
	payload := []byte(`{"status":"completed","Status":"failed"}`)
	for _, tc := range []struct {
		name string
		fn   func([]byte) error
	}{
		{"ValidateManifest", ValidateManifest},
		{"ValidateLLMInput", ValidateLLMInput},
		{"ValidateLLMBatch", ValidateLLMBatch},
		{"ValidateBatchSummary", ValidateBatchSummary},
		{"ValidateTour", ValidateTour},
	} {
		if err := tc.fn(payload); err == nil || !strings.Contains(err.Error(), "duplicate JSON key") {
			t.Fatalf("%s: expected duplicate key error for case collision, got %v", tc.name, err)
		}
	}
}
