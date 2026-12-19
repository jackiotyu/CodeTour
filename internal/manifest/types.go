package manifest

import "github.com/codetour/codetour/internal/git"

const (
	SchemaVersion = "1.0"

	LLMModeSingle  = "single"
	LLMModeBatched = "batched"
)

// MappingStatus describes how accurately a Chunk maps to current source locations.
type MappingStatus string

const (
	MappingExact       MappingStatus = "exact"
	MappingFallback    MappingStatus = "fallback"
	MappingUnavailable MappingStatus = "unavailable"
)

// SourceLocation represents a 1-indexed inclusive line span in a specific file version.
type SourceLocation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// ChunkLocation distinguishes old-version and new-version source locations.
type ChunkLocation struct {
	Old *SourceLocation `json:"old,omitempty"`
	New *SourceLocation `json:"new,omitempty"`
}

// DiffLine is a single line inside a Chunk diff hunk.
type DiffLine struct {
	Type    string `json:"type"` // context | added | removed
	OldLine int    `json:"old_line,omitempty"`
	NewLine int    `json:"new_line,omitempty"`
	Code    string `json:"code"`
}

// DiffHunk captures a unified diff hunk belonging to a Chunk.
type DiffHunk struct {
	Header   string     `json:"header,omitempty"`
	OldStart int        `json:"old_start"`
	OldCount int        `json:"old_count"`
	NewStart int        `json:"new_start"`
	NewCount int        `json:"new_count"`
	Lines    []DiffLine `json:"lines"`
}

// Chunk is the deterministic atomic review unit produced by CodeTour CLI.
type Chunk struct {
	ID            string          `json:"chunk_id"`
	Path          string          `json:"path"`
	OldPath       string          `json:"old_path,omitempty"`
	Language      string          `json:"language"`
	Kind          string          `json:"kind"`
	Symbol        string          `json:"symbol,omitempty"`
	ChangeType    string          `json:"change_type"`
	MappingStatus MappingStatus   `json:"mapping_status"`
	MappingReason string          `json:"mapping_reason,omitempty"`
	IsBinary      bool            `json:"is_binary"`
	Truncated     bool            `json:"truncated"`
	Location      ChunkLocation   `json:"location"`
	ASTLocation   *ChunkLocation  `json:"ast_location,omitempty"`
	HunkLocations []ChunkLocation `json:"hunk_locations,omitempty"`
	DiffHunks     []DiffHunk      `json:"diff_hunks"`
}

// RepositoryInfo records non-sensitive repo metadata inside Manifest.
type RepositoryInfo struct {
	Branch     string   `json:"branch,omitempty"`
	Scope      string   `json:"scope"`
	BaseRef    string   `json:"base_ref,omitempty"`
	BaseCommit string   `json:"base_commit,omitempty"`
	HeadCommit string   `json:"head_commit,omitempty"`
	Languages  []string `json:"languages"`
}

// Stats summarizes manifest coverage and fallback metrics.
type Stats struct {
	FilesTotal        int `json:"files_total"`
	ChunksTotal       int `json:"chunks_total"`
	ExactChunks       int `json:"exact_chunks"`
	FallbackChunks    int `json:"fallback_chunks"`
	UnavailableChunks int `json:"unavailable_chunks"`
	BinaryFiles       int `json:"binary_files"`
	UnsupportedFiles  int `json:"unsupported_files"`
}

// FileSummary records per-file metadata including binary/unsupported/parse-error status.
type FileSummary struct {
	Path         string `json:"path"`
	OldPath      string `json:"old_path,omitempty"`
	Language     string `json:"language"`
	ChangeType   string `json:"change_type"`
	IsBinary     bool   `json:"is_binary"`
	IsUntracked  bool   `json:"is_untracked"`
	ASTSupported bool   `json:"ast_supported"`
	Oversized    bool   `json:"oversized,omitempty"`
	ParseError   string `json:"parse_error,omitempty"`
	ChunkCount   int    `json:"chunk_count"`
}

// Manifest is the authoritative deterministic index of all chunks and locations.
type Manifest struct {
	SchemaVersion string         `json:"schema_version"`
	GeneratedAt   string         `json:"generated_at"`
	Repository    RepositoryInfo `json:"repository"`
	Stats         Stats          `json:"stats"`
	Files         []FileSummary  `json:"files"`
	Chunks        []Chunk        `json:"chunks"`
}

// Snapshot records the exact repo state and file fingerprints at prepare time.
type Snapshot struct {
	SchemaVersion string                `json:"schema_version"`
	GeneratedAt   string                `json:"generated_at"`
	RepoRoot      string                `json:"repo_root"`
	Branch        string                `json:"branch,omitempty"`
	Scope         string                `json:"scope"`
	BaseRef       string                `json:"base_ref,omitempty"`
	BaseCommit    string                `json:"base_commit,omitempty"`
	HeadCommit    string                `json:"head_commit,omitempty"`
	Files         []git.FileFingerprint `json:"files"`
}

// FreshnessReport describes whether the working tree still matches Snapshot.
type FreshnessReport struct {
	IsStale      bool     `json:"is_stale"`
	CheckedAt    string   `json:"checked_at"`
	Reasons      []string `json:"reasons,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
}

// LLMInput is the line-number-free semantic input given to the coding agent.
// In "single" mode it includes Chunks directly; in "batched" mode it contains only
// lightweight metadata, ChunkIndex, and batch file references (no diff excerpts).
type LLMInput struct {
	SchemaVersion string               `json:"schema_version"`
	Task          string               `json:"task"`
	Mode          string               `json:"mode"`
	Repository    LLMRepository        `json:"repository"`
	Stats         LLMStats             `json:"stats"`
	Constraints   LLMConstraints       `json:"constraints"`
	Batching      LLMBatching          `json:"batching"`
	ChunkIndex    []LLMChunkIndexEntry `json:"chunk_index,omitempty"`
	Chunks        []LLMChunk           `json:"chunks,omitempty"`
}

// LLMConstraints records explicit analysis rules passed to both single and batched flows.
type LLMConstraints struct {
	AllowedChunkIDsOnly    bool `json:"allowed_chunk_ids_only"`
	RequireAllChunks       bool `json:"require_all_chunks"`
	NoLineNumbers          bool `json:"no_line_numbers"`
	NoDuplicateChunks      bool `json:"no_duplicate_chunks"`
	InferredCrossBatchOnly bool `json:"inferred_cross_batch_only"`
	FailOnBatchError       bool `json:"fail_on_batch_error"`
}

type LLMRepository struct {
	Languages []string `json:"languages"`
}

type LLMStats struct {
	FilesTotal       int `json:"files_total"`
	ChunksTotal      int `json:"chunks_total"`
	BinaryFiles      int `json:"binary_files"`
	UnsupportedFiles int `json:"unsupported_files"`
}

type LLMBatching struct {
	TotalBatches      int        `json:"total_batches"`
	MaxChunksPerBatch int        `json:"max_chunks_per_batch"`
	MaxCharsPerBatch  int        `json:"max_chars_per_batch"`
	MaxExcerptLines   int        `json:"max_excerpt_lines"`
	MaxExcerptChars   int        `json:"max_excerpt_chars"`
	MaxLineChars      int        `json:"max_line_chars,omitempty"`
	Batches           []LLMBatch `json:"batches"`
}

type LLMBatch struct {
	BatchIndex     int      `json:"batch_index"`
	File           string   `json:"file,omitempty"`
	SummaryFile    string   `json:"summary_file,omitempty"`
	ChunkCount     int      `json:"chunk_count"`
	EstimatedChars int      `json:"estimated_chars"`
	ChunkIDs       []string `json:"chunk_ids"`
}

// LLMChunkIndexEntry is the excerpt-free global index record for batched mode.
type LLMChunkIndexEntry struct {
	ChunkID        string        `json:"chunk_id"`
	BatchIndex     int           `json:"batch_index"`
	Path           string        `json:"path"`
	OldPath        string        `json:"old_path,omitempty"`
	Language       string        `json:"language"`
	Kind           string        `json:"kind"`
	Symbol         string        `json:"symbol,omitempty"`
	ChangeType     string        `json:"change_type"`
	MappingStatus  MappingStatus `json:"mapping_status"`
	IsBinary       bool          `json:"is_binary"`
	Truncated      bool          `json:"truncated"`
	TotalDiffLines int           `json:"total_diff_lines"`
	ExcerptChars   int           `json:"excerpt_chars"`
}

// LLMBatchFile is the standalone payload written to batches/batch_NNN.json in batched mode.
type LLMBatchFile struct {
	SchemaVersion  string         `json:"schema_version"`
	Task           string         `json:"task"`
	BatchIndex     int            `json:"batch_index"`
	TotalBatches   int            `json:"total_batches"`
	SummaryFile    string         `json:"summary_file"`
	ChunkCount     int            `json:"chunk_count"`
	EstimatedChars int            `json:"estimated_chars"`
	ChunkIDs       []string       `json:"chunk_ids"`
	Constraints    LLMConstraints `json:"constraints"`
	Chunks         []LLMChunk     `json:"chunks"`
}

// LLMInputBundle holds the global llm-input index plus optional per-batch payload files.
type LLMInputBundle struct {
	Index   LLMInput
	Batches []LLMBatchFile
}

type LLMDiffLine struct {
	Type string `json:"type"`
	Code string `json:"code"`
}

type LLMChunk struct {
	ChunkID        string        `json:"chunk_id"`
	Path           string        `json:"path"`
	OldPath        string        `json:"old_path,omitempty"`
	Language       string        `json:"language"`
	Kind           string        `json:"kind"`
	Symbol         string        `json:"symbol,omitempty"`
	ChangeType     string        `json:"change_type"`
	MappingStatus  MappingStatus `json:"mapping_status"`
	IsBinary       bool          `json:"is_binary"`
	Truncated      bool          `json:"truncated"`
	TotalDiffLines int           `json:"total_diff_lines"`
	ExcerptChars   int           `json:"excerpt_chars"`
	DiffExcerpt    []LLMDiffLine `json:"diff_excerpt"`
}
