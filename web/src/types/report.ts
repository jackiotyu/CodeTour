export interface SourceLocation {
  path: string
  start_line: number
  end_line: number
}

export interface ChunkLocation {
  old?: SourceLocation
  new?: SourceLocation
}

export interface DiffLine {
  type: 'context' | 'added' | 'removed'
  old_line?: number
  new_line?: number
  code: string
}

export interface DiffHunk {
  header?: string
  old_start: number
  old_count: number
  new_start: number
  new_count: number
  lines: DiffLine[]
}

export interface Chunk {
  chunk_id: string
  path: string
  old_path?: string
  language: string
  kind: string
  symbol?: string
  change_type: 'added' | 'modified' | 'deleted' | 'renamed'
  mapping_status: 'exact' | 'fallback' | 'unavailable'
  mapping_reason?: string
  is_binary: boolean
  truncated: boolean
  location: ChunkLocation
  ast_location?: ChunkLocation
  hunk_locations?: ChunkLocation[]
  diff_hunks: DiffHunk[]
}

export interface FileSummary {
  path: string
  old_path?: string
  language: string
  change_type: string
  is_binary: boolean
  is_untracked: boolean
  ast_supported: boolean
  oversized?: boolean
  parse_error?: string
  chunk_count: number
}

export interface ManifestStats {
  files_total: number
  chunks_total: number
  exact_chunks: number
  fallback_chunks: number
  unavailable_chunks: number
  binary_files: number
  unsupported_files: number
}

export interface Manifest {
  schema_version: string
  generated_at: string
  repository: {
    branch?: string
    scope: string
    base_ref?: string
    base_commit?: string
    head_commit?: string
    languages: string[]
  }
  stats: ManifestStats
  files: FileSummary[]
  chunks: Chunk[]
}

export interface Section {
  section_id: string
  title: string
  summary: string
  chunk_ids: string[]
  confidence: 'high' | 'medium' | 'low'
}

export interface Risk {
  risk_id: string
  severity: 'high' | 'medium' | 'low'
  category: string
  title: string
  description: string
  chunk_ids: string[]
  suggested_check: string
  confidence: 'high' | 'medium' | 'low'
}

export interface Question {
  question_id?: string
  question: string
  chunk_ids?: string[]
}

export interface Tour {
  schema_version: string
  overview: string
  sections: Section[]
  risks: Risk[]
  questions: Question[]
}

export interface FreshnessReport {
  is_stale: boolean
  checked_at?: string
  reasons?: string[]
  changed_files?: string[]
}

export interface EditorLinks {
  vscode: string
  cursor: string
}

export interface ReportPayload {
  generated_at: string
  default_editor: 'vscode' | 'cursor'
  freshness: FreshnessReport
  manifest: Manifest
  tour: Tour
  editor_links: Record<string, EditorLinks>
}
