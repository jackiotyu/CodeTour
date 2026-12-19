package schema

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/codetour/codetour/schemas"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var (
	once               sync.Once
	compileErr         error
	manifestSchema     *jsonschema.Schema
	llmInputSchema     *jsonschema.Schema
	llmBatchSchema     *jsonschema.Schema
	batchSummarySchema *jsonschema.Schema
	tourOutputSchema   *jsonschema.Schema
)

func initSchemas() {
	once.Do(func() {
		manifestSchema, compileErr = compileOne("chunk-manifest.schema.json")
		if compileErr != nil {
			return
		}
		llmInputSchema, compileErr = compileOne("llm-input.schema.json")
		if compileErr != nil {
			return
		}
		llmBatchSchema, compileErr = compileOne("llm-batch.schema.json")
		if compileErr != nil {
			return
		}
		batchSummarySchema, compileErr = compileOne("batch-summary.schema.json")
		if compileErr != nil {
			return
		}
		tourOutputSchema, compileErr = compileOne("tour-output.schema.json")
	})
}

func compileOne(filename string) (*jsonschema.Schema, error) {
	raw, err := schemas.FS.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("read embedded schema %s: %w", filename, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse schema %s: %w", filename, err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	url := "https://codetour.local/schemas/" + filename
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("register schema %s: %w", filename, err)
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("compile schema %s: %w", filename, err)
	}
	return s, nil
}

func validateWith(s *jsonschema.Schema, data []byte) error {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := checkNoDuplicateJSONKeys(data); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := s.Validate(inst); err != nil {
		return err
	}
	return nil
}

// ValidateManifest checks manifest JSON against chunk-manifest.schema.json.
func ValidateManifest(data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	return validateWith(manifestSchema, data)
}

// ValidateLLMInput checks llm-input JSON against llm-input.schema.json.
func ValidateLLMInput(data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	return validateWith(llmInputSchema, data)
}

// ValidateLLMBatch checks a batch input JSON file against llm-batch.schema.json.
func ValidateLLMBatch(data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	return validateWith(llmBatchSchema, data)
}

// ValidateBatchSummary checks a Stage 1 batch summary JSON file against batch-summary.schema.json.
func ValidateBatchSummary(data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	return validateWith(batchSummarySchema, data)
}

// ValidateTour checks tour JSON against tour-output.schema.json.
func ValidateTour(data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	return validateWith(tourOutputSchema, data)
}
