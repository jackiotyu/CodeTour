package tour

// Tour represents the validated semantic review tour produced by the coding agent.
type Tour struct {
	SchemaVersion string     `json:"schema_version"`
	Overview      string     `json:"overview"`
	Sections      []Section  `json:"sections"`
	Risks         []Risk     `json:"risks"`
	Questions     []Question `json:"questions"`
}

// Section groups related chunks in human-friendly reading order.
type Section struct {
	ID         string   `json:"section_id"`
	Title      string   `json:"title"`
	Summary    string   `json:"summary"`
	ChunkIDs   []string `json:"chunk_ids"`
	Confidence string   `json:"confidence"`
}

// Risk highlights a potential review priority grounded in concrete evidence chunks.
type Risk struct {
	ID             string   `json:"risk_id"`
	Severity       string   `json:"severity"`
	Category       string   `json:"category"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	ChunkIDs       []string `json:"chunk_ids"`
	SuggestedCheck string   `json:"suggested_check"`
	Confidence     string   `json:"confidence"`
}

const (
	BatchStatusCompleted = "completed"
	BatchStatusFailed    = "failed"
	InferredBasis        = "inferred"
)

// BatchSummary is the Stage 1 lightweight semantic output for a single batch.
type BatchSummary struct {
	SchemaVersion string              `json:"schema_version"`
	BatchIndex    int                 `json:"batch_index"`
	TotalBatches  int                 `json:"total_batches"`
	Status        string              `json:"status"`
	Error         string              `json:"error,omitempty"`
	BatchNotes    string              `json:"batch_notes,omitempty"`
	Chunks        []BatchChunkSummary `json:"chunks"`
}

// BatchChunkSummary summarizes one chunk within a batch for Stage 2 global orchestration.
type BatchChunkSummary struct {
	ChunkID               string           `json:"chunk_id"`
	ChangeIntent          string           `json:"change_intent"`
	BehaviorChange        string           `json:"behavior_change"`
	PotentialRisks        []BatchChunkRisk `json:"potential_risks"`
	ReviewFocus           []string         `json:"review_focus"`
	RelatedChunksInferred []InferredLink   `json:"related_chunks_inferred"`
	Uncertainties         []string         `json:"uncertainties"`
}

// BatchChunkRisk records a potential risk spotted during Stage 1 batch analysis.
type BatchChunkRisk struct {
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	Summary        string `json:"summary"`
	SuggestedCheck string `json:"suggested_check"`
	Confidence     string `json:"confidence"`
}

// InferredLink records a model-inferred cross-chunk or cross-batch relationship.
type InferredLink struct {
	TargetChunkID string `json:"target_chunk_id,omitempty"`
	TargetHint    string `json:"target_hint,omitempty"`
	Relation      string `json:"relation"`
	Basis         string `json:"basis"`
	Confidence    string `json:"confidence"`
}

// Question captures an unresolved uncertainty for the reviewer.
type Question struct {
	ID       string   `json:"question_id,omitempty"`
	Question string   `json:"question"`
	ChunkIDs []string `json:"chunk_ids,omitempty"`
}
