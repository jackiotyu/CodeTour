<script setup lang="ts">
import type { FreshnessReport, ManifestStats } from '../types/report'

defineProps<{
  branch?: string
  scope: string
  stats: ManifestStats
  freshness: FreshnessReport
  editor: 'vscode' | 'cursor'
}>()

defineEmits<{
  (e: 'update:editor', value: 'vscode' | 'cursor'): void
}>()
</script>

<template>
  <header class="header">
    <div class="header-main">
      <div class="brand">
        <span class="brand-mark">CT</span>
        <span class="brand-title">CodeTour</span>
        <span class="badge badge-neutral">{{ scope }}</span>
        <span v-if="branch" class="badge badge-neutral">{{ branch }}</span>
      </div>

      <div class="header-stats">
        <span><strong>{{ stats.files_total }}</strong> files</span>
        <span><strong>{{ stats.chunks_total }}</strong> chunks</span>
        <span v-if="stats.fallback_chunks > 0" class="stat-warn">
          {{ stats.fallback_chunks }} fallback
        </span>
        <span v-if="stats.binary_files > 0" class="stat-muted">
          {{ stats.binary_files }} binary
        </span>
        <span v-if="stats.unsupported_files > 0" class="stat-muted">
          {{ stats.unsupported_files }} non-AST
        </span>
      </div>

      <div class="header-actions">
        <label class="editor-select-label">
          Editor
          <select
            class="editor-select"
            :value="editor"
            @change="$emit('update:editor', ($event.target as HTMLSelectElement).value as 'vscode' | 'cursor')"
          >
            <option value="vscode">VS Code</option>
            <option value="cursor">Cursor</option>
          </select>
        </label>
      </div>
    </div>

    <div v-if="freshness.is_stale" class="stale-banner" role="alert">
      <strong>Snapshot is stale.</strong>
      Line numbers and editor links are disabled for modified files. Re-run
      <code>codetour prepare</code> and regenerate the tour.
      <span v-if="freshness.changed_files && freshness.changed_files.length">
        Changed: {{ freshness.changed_files.join(', ') }}
      </span>
    </div>
  </header>
</template>
