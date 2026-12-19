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

// Question captures an unresolved uncertainty for the reviewer.
type Question struct {
	ID       string   `json:"question_id,omitempty"`
	Question string   `json:"question"`
	ChunkIDs []string `json:"chunk_ids,omitempty"`
}
