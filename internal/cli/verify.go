package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/codetour/codetour/internal/manifest"
	"github.com/codetour/codetour/internal/schema"
	"github.com/codetour/codetour/internal/tour"
)

type validatedLLMArtifacts struct {
	Present    bool
	Mode       string
	BatchCount int
	LLM        manifest.LLMInput
	Summaries  []tour.BatchSummary
}

func loadAndValidateLLMArtifacts(m manifest.Manifest, llmPath string, explicit bool) (validatedLLMArtifacts, []string, error) {
	llmBytes, err := os.ReadFile(llmPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return validatedLLMArtifacts{}, nil, nil
		}
		return validatedLLMArtifacts{}, nil, fmt.Errorf("read llm-input %s: %w", llmPath, err)
	}

	dec := json.NewDecoder(bytes.NewReader(llmBytes))
	dec.DisallowUnknownFields()
	var llm manifest.LLMInput
	if err := dec.Decode(&llm); err != nil {
		return validatedLLMArtifacts{}, nil, fmt.Errorf("parse llm-input %s: %w", llmPath, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return validatedLLMArtifacts{}, nil, fmt.Errorf("parse llm-input %s: unexpected trailing content after JSON object", llmPath)
	}

	if err := schema.ValidateLLMInput(llmBytes); err != nil {
		return validatedLLMArtifacts{}, []string{fmt.Sprintf("llm-input schema validation failed: %v", err)}, errors.New("llm-input validation failed")
	}

	if err := manifest.ValidateLLMInputAgainstManifest(m, llm); err != nil {
		return validatedLLMArtifacts{}, []string{err.Error()}, errors.New("llm-input validation failed")
	}

	var summaries []tour.BatchSummary
	if llm.Mode == manifest.LLMModeBatched {
		baseDir := filepath.Dir(llmPath)
		var errs []string
		if inputErrs, err := tour.ValidateBatchInputFiles(m, llm, baseDir); err != nil {
			errs = append(errs, inputErrs...)
		}
		var sErrs []string
		var sErr error
		summaries, sErrs, sErr = tour.ValidateAllBatchSummaries(m, llm, baseDir)
		if sErr != nil {
			errs = append(errs, sErrs...)
		}
		if len(errs) > 0 {
			return validatedLLMArtifacts{}, errs, fmt.Errorf("batch artifact validation failed with %d error(s)", len(errs))
		}
	}

	return validatedLLMArtifacts{
		Present:    true,
		Mode:       llm.Mode,
		BatchCount: len(summaries),
		LLM:        llm,
		Summaries:  summaries,
	}, nil, nil
}
