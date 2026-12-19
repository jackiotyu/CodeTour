package tour

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
)

// Validate strictly verifies tourJSON against JSON Schema AND all anti-hallucination
// business constraints derived from manifest.Manifest.
func Validate(m manifest.Manifest, tourJSON []byte) (*Tour, []string, error) {
	// 1. Strict JSON decode (reject incomplete/malformed JSON, unknown fields, trailing data).
	dec := json.NewDecoder(bytes.NewReader(tourJSON))
	dec.DisallowUnknownFields()
	var t Tour
	if err := dec.Decode(&t); err != nil {
		return nil, []string{fmt.Sprintf("JSON syntax/field error: %v", err)}, errors.New("tour validation failed")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, []string{"unexpected trailing content after JSON object"}, errors.New("tour validation failed")
	}

	var errs []string

	// 2. JSON Schema validation.
	if err := schema.ValidateTour(tourJSON); err != nil {
		errs = append(errs, fmt.Sprintf("schema validation failed: %v", err))
	}

	// 3. Business constraints against manifest chunks.
	validChunks := make(map[string]struct{}, len(m.Chunks))
	for _, c := range m.Chunks {
		validChunks[c.ID] = struct{}{}
	}

	seenSections := map[string]struct{}{}
	assigned := map[string]string{} // chunk_id -> section_id

	for _, s := range t.Sections {
		if _, dup := seenSections[s.ID]; dup {
			errs = append(errs, fmt.Sprintf("duplicate section_id %q", s.ID))
		}
		seenSections[s.ID] = struct{}{}

		for _, cid := range s.ChunkIDs {
			if _, ok := validChunks[cid]; !ok {
				errs = append(errs, fmt.Sprintf("section %q references unknown chunk_id %q", s.ID, cid))
				continue
			}
			if prev, dup := assigned[cid]; dup {
				errs = append(errs, fmt.Sprintf("chunk_id %q assigned multiple times (sections %q and %q)", cid, prev, s.ID))
				continue
			}
			assigned[cid] = s.ID
		}
	}

	// Check 100% coverage of manifest chunks.
	var missing []string
	for _, c := range m.Chunks {
		if _, ok := assigned[c.ID]; !ok {
			missing = append(missing, c.ID)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		errs = append(errs, fmt.Sprintf("missing chunk_ids not covered by any section: %v", missing))
	}

	// Check risks have unique IDs and at least one valid evidence chunk.
	seenRisks := map[string]struct{}{}
	for _, r := range t.Risks {
		if _, dup := seenRisks[r.ID]; dup {
			errs = append(errs, fmt.Sprintf("duplicate risk_id %q", r.ID))
		}
		seenRisks[r.ID] = struct{}{}

		validEvidence := 0
		for _, cid := range r.ChunkIDs {
			if _, ok := validChunks[cid]; !ok {
				errs = append(errs, fmt.Sprintf("risk %q references unknown chunk_id %q", r.ID, cid))
				continue
			}
			validEvidence++
		}
		if validEvidence == 0 {
			errs = append(errs, fmt.Sprintf("risk %q has no valid evidence chunk_ids", r.ID))
		}
	}

	// Check question chunk references.
	for i, q := range t.Questions {
		qid := q.ID
		if qid == "" {
			qid = fmt.Sprintf("#%d", i+1)
		}
		for _, cid := range q.ChunkIDs {
			if _, ok := validChunks[cid]; !ok {
				errs = append(errs, fmt.Sprintf("question %s references unknown chunk_id %q", qid, cid))
			}
		}
	}

	if len(errs) > 0 {
		return nil, errs, fmt.Errorf("tour validation failed with %d error(s)", len(errs))
	}
	return &t, nil, nil
}
