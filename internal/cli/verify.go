package cli

import (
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
	Mode       string
	BatchCount int
}

func readStrictJSON[T any](path string) (T, []byte, error) {
	var zero T
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, nil, fmt.Errorf("read %s: %w", path, err)
	}
	var dst T
	if err := schema.DecodeStrictJSON(data, &dst); err != nil {
		return zero, nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return dst, data, nil
}

func readValidatedManifest(path string) (manifest.Manifest, error) {
	m, raw, err := readStrictJSON[manifest.Manifest](path)
	if err != nil {
		return manifest.Manifest{}, err
	}
	if err := schema.ValidateManifest(raw); err != nil {
		return manifest.Manifest{}, fmt.Errorf("manifest %s schema validation failed: %w", path, err)
	}
	return m, nil
}

func loadAndValidateLLMArtifacts(m manifest.Manifest, llmPath string, explicit bool) (validatedLLMArtifacts, []string, error) {
	llmBytes, err := os.ReadFile(llmPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return validatedLLMArtifacts{}, nil, nil
		}
		return validatedLLMArtifacts{}, nil, fmt.Errorf("read llm-input %s: %w", llmPath, err)
	}

	var llm manifest.LLMInput
	if err := schema.DecodeStrictJSON(llmBytes, &llm); err != nil {
		return validatedLLMArtifacts{}, nil, fmt.Errorf("parse llm-input %s: %w", llmPath, err)
	}

	if err := schema.ValidateLLMInput(llmBytes); err != nil {
		return validatedLLMArtifacts{}, []string{fmt.Sprintf("llm-input schema validation failed: %v", err)}, errors.New("LLM artifacts validation failed")
	}

	proj, err := manifest.ValidateLLMInputWithProjection(m, llm)
	if err != nil {
		return validatedLLMArtifacts{}, []string{err.Error()}, errors.New("LLM artifacts validation failed")
	}

	var batchCount int
	if llm.Mode == manifest.LLMModeBatched {
		summaries, errs, err := tour.ValidateBatchedArtifactsWithProjection(m, llm, proj, filepath.Dir(llmPath))
		if err != nil {
			return validatedLLMArtifacts{}, errs, fmt.Errorf("LLM artifacts validation failed with %d error(s)", len(errs))
		}
		batchCount = len(summaries)
	}

	return validatedLLMArtifacts{Mode: llm.Mode, BatchCount: batchCount}, nil, nil
}

func validateSingleBatch(m manifest.Manifest, llmPath string, batchIndex int, stdout, stderr io.Writer) error {
	llm, llmBytes, err := readStrictJSON[manifest.LLMInput](llmPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return err
	}
	if err := schema.ValidateLLMInput(llmBytes); err != nil {
		fmt.Fprintf(stderr, "error: llm-input schema validation failed: %v\n", err)
		return err
	}
	if err := manifest.ValidateLLMInputAgainstManifest(m, llm); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return err
	}
	if llm.Mode != manifest.LLMModeBatched {
		err := fmt.Errorf("--batch requires batched mode (got %q)", llm.Mode)
		fmt.Fprintf(stderr, "error: %v\n", err)
		return err
	}
	var target *manifest.LLMBatch
	for i := range llm.Batching.Batches {
		if llm.Batching.Batches[i].BatchIndex == batchIndex {
			target = &llm.Batching.Batches[i]
			break
		}
	}
	if target == nil {
		err := fmt.Errorf("batch %d not found (total_batches=%d)", batchIndex, llm.Batching.TotalBatches)
		fmt.Fprintf(stderr, "error: %v\n", err)
		return err
	}
	errs, err := tour.ValidateSingleBatchArtifacts(m, llm, filepath.Dir(llmPath), *target)
	if err != nil {
		fmt.Fprintf(stderr, "Batch %d validation FAILED (%d issue(s)):\n", batchIndex, len(errs))
		for _, e := range errs {
			fmt.Fprintf(stderr, "  - %s\n", e)
		}
		return err
	}
	fmt.Fprintf(stdout, "Batch %d validation OK (%d chunk(s), total_batches=%d).\n", batchIndex, len(target.ChunkIDs), llm.Batching.TotalBatches)
	return nil
}
