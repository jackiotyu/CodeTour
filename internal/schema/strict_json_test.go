package schema

import (
	"strings"
	"testing"
)

func TestDecodeStrictJSON(t *testing.T) {
	type item struct {
		ID int `json:"id"`
	}
	type payload struct {
		A      any    `json:"a"`
		B      any    `json:"b"`
		Nested *item  `json:"nested"`
		Items  []item `json:"items"`
	}

	tests := []struct {
		name    string
		input   string
		dst     func() any
		wantErr string
	}{
		{
			name:    "top-level duplicate key",
			input:   `{"a":1,"a":2}`,
			dst:     func() any { return &payload{} },
			wantErr: `duplicate JSON key "a" at $`,
		},
		{
			name:    "unicode escape duplicate key",
			input:   `{"a":1,"\u0061":2}`,
			dst:     func() any { return &payload{} },
			wantErr: `duplicate JSON key "a" at $`,
		},
		{
			name:    "nested object duplicate key",
			input:   `{"nested":{"id":1,"id":2}}`,
			dst:     func() any { return &payload{} },
			wantErr: `duplicate JSON key "id" at $.nested`,
		},
		{
			name:    "array of objects duplicate key",
			input:   `{"items":[{"id":1},{"id":2,"id":3}]}`,
			dst:     func() any { return &payload{} },
			wantErr: `duplicate JSON key "id" at $.items[1]`,
		},
		{
			name:  "same key in sibling objects allowed",
			input: `{"a":{"id":1},"b":{"id":2}}`,
			dst:   func() any { return &payload{} },
		},
		{
			name:  "same key in parent and child objects allowed",
			input: `{"a":{"a":1}}`,
			dst:   func() any { return &payload{} },
		},
		{
			name:  "same key in different array elements allowed",
			input: `[{"id":1},{"id":2}]`,
			dst:   func() any { return &[]item{} },
		},
		{
			name:    "unknown field rejected",
			input:   `{"unknown":1}`,
			dst:     func() any { return &payload{} },
			wantErr: `json: unknown field "unknown"`,
		},
		{
			name:    "trailing object rejected",
			input:   `{}{}`,
			dst:     func() any { return &payload{} },
			wantErr: "unexpected trailing content after JSON object",
		},
		{
			name:    "trailing number rejected",
			input:   `{} 123`,
			dst:     func() any { return &payload{} },
			wantErr: "unexpected trailing content after JSON object",
		},
		{
			name:    "trailing null rejected",
			input:   `{} null`,
			dst:     func() any { return &payload{} },
			wantErr: "unexpected trailing content after JSON object",
		},
		{
			name:    "trailing garbage rejected",
			input:   `{} garbage`,
			dst:     func() any { return &payload{} },
			wantErr: "unexpected trailing content after JSON object",
		},
		{
			name:  "trailing whitespace accepted",
			input: "{}\n\t ",
			dst:   func() any { return &payload{} },
		},
		{
			name:    "malformed JSON rejected",
			input:   `{"a":}`,
			dst:     func() any { return &payload{} },
			wantErr: "invalid character",
		},
		{
			name:    "incomplete JSON rejected",
			input:   `{"a":1`,
			dst:     func() any { return &payload{} },
			wantErr: "unexpected EOF",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := DecodeStrictJSON([]byte(tc.input), tc.dst())
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestSchemaValidatorsRejectDuplicateKeys(t *testing.T) {
	dup := []byte(`{"a":1,"a":2}`)
	tests := []struct {
		name string
		fn   func([]byte) error
	}{
		{name: "ValidateBatchSummary", fn: ValidateBatchSummary},
		{name: "ValidateLLMInput", fn: ValidateLLMInput},
		{name: "ValidateLLMBatch", fn: ValidateLLMBatch},
		{name: "ValidateTour", fn: ValidateTour},
		{name: "ValidateManifest", fn: ValidateManifest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn(dup)
			if err == nil {
				t.Fatalf("%s accepted duplicate JSON keys", tc.name)
			}
			if !strings.Contains(err.Error(), "duplicate JSON key") {
				t.Fatalf("%s returned unexpected error: %v", tc.name, err)
			}
		})
	}
}
