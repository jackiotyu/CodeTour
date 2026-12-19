package manifest

import "github.com/codetour/codetour/internal/git"

const SchemaVersion = "1.0"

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
type LLMInput struct {
	SchemaVersion string        `json:"schema_version"`
	Task          string        `json:"task"`
	Repository    LLMRepository `json:"repository"`
	Stats         LLMStats      `json:"stats"`
	Batching      LLMBatching   `json:"batching"`
	Chunks        []LLMChunk    `json:"chunks"`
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
	TotalBatches int        `json:"total_batches"`
	BatchSize    int        `json:"batch_size"`
	Batches      []LLMBatch `json:"batches"`
}

type LLMBatch struct {
	BatchIndex int      `json:"batch_index"`
	ChunkIDs   []string `json:"chunk_ids"`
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
	DiffExcerpt    []LLMDiffLine `json:"diff_excerpt"`
}
