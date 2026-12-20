package schema

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/codetour/codetour/schemas"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

type schemaID int

const (
	schemaManifest schemaID = iota
	schemaLLMInput
	schemaLLMBatch
	schemaBatchSummary
	schemaTourOutput
	schemaCount
)

var schemaFiles = [schemaCount]string{
	schemaManifest:     "chunk-manifest.schema.json",
	schemaLLMInput:     "llm-input.schema.json",
	schemaLLMBatch:     "llm-batch.schema.json",
	schemaBatchSummary: "batch-summary.schema.json",
	schemaTourOutput:   "tour-output.schema.json",
}

var (
	once       sync.Once
	compileErr error
	compiled   [schemaCount]*jsonschema.Schema
)

func initSchemas() {
	once.Do(func() {
		for id, filename := range schemaFiles {
			s, err := compileOne(filename)
			if err != nil {
				compileErr = err
				return
			}
			compiled[id] = s
		}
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

func validateSchemaID(id schemaID, data []byte) error {
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := checkNoDuplicateJSONKeys(data); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return compiled[id].Validate(inst)
}

func decodeAndValidate(id schemaID, data []byte, dst any) error {
	if err := DecodeStrictJSON(data, dst); err != nil {
		return err
	}
	initSchemas()
	if compileErr != nil {
		return compileErr
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return compiled[id].Validate(inst)
}

// ValidateManifest checks manifest JSON against chunk-manifest.schema.json.
func ValidateManifest(data []byte) error { return validateSchemaID(schemaManifest, data) }

// ValidateLLMInput checks llm-input JSON against llm-input.schema.json.
func ValidateLLMInput(data []byte) error { return validateSchemaID(schemaLLMInput, data) }

// ValidateLLMBatch checks a batch input JSON file against llm-batch.schema.json.
func ValidateLLMBatch(data []byte) error { return validateSchemaID(schemaLLMBatch, data) }

// ValidateBatchSummary checks a Stage 1 batch summary JSON file against batch-summary.schema.json.
func ValidateBatchSummary(data []byte) error { return validateSchemaID(schemaBatchSummary, data) }

// ValidateTour checks tour JSON against tour-output.schema.json.
func ValidateTour(data []byte) error { return validateSchemaID(schemaTourOutput, data) }

// DecodeAndValidateManifest strictly decodes and schema-validates manifest JSON in a single duplicate-key pass.
func DecodeAndValidateManifest(data []byte, dst any) error {
	return decodeAndValidate(schemaManifest, data, dst)
}

// DecodeAndValidateLLMInput strictly decodes and schema-validates llm-input JSON in a single duplicate-key pass.
func DecodeAndValidateLLMInput(data []byte, dst any) error {
	return decodeAndValidate(schemaLLMInput, data, dst)
}

// DecodeAndValidateLLMBatch strictly decodes and schema-validates batch input JSON in a single duplicate-key pass.
func DecodeAndValidateLLMBatch(data []byte, dst any) error {
	return decodeAndValidate(schemaLLMBatch, data, dst)
}

// DecodeAndValidateBatchSummary strictly decodes and schema-validates batch summary JSON in a single duplicate-key pass.
func DecodeAndValidateBatchSummary(data []byte, dst any) error {
	return decodeAndValidate(schemaBatchSummary, data, dst)
}

// DecodeAndValidateTour strictly decodes and schema-validates tour JSON in a single duplicate-key pass.
func DecodeAndValidateTour(data []byte, dst any) error {
	return decodeAndValidate(schemaTourOutput, data, dst)
}
