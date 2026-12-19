<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Chunk, EditorLinks, Section } from '../types/report'
import { copyText, formatLocation } from '../utils/data'
import { highlightLine } from '../utils/highlight'

const props = defineProps<{
  chunk: Chunk | null
  section: Section | null
  links: EditorLinks | null
  editor: 'vscode' | 'cursor'
  selected: boolean
}>()

const emit = defineEmits<{
  (e: 'toggle-select', chunkId: string): void
}>()

const copiedLabel = ref('')

const locationLabel = computed(() => {
  if (!props.chunk) return ''
  if (props.chunk.mapping_status === 'unavailable' || !props.chunk.location.new) {
    if (props.chunk.location.old) {
      return `old: ${formatLocation(
        props.chunk.location.old.path,
        props.chunk.location.old.start_line,
        props.chunk.location.old.end_line,
      )} (current unavailable)`
    }
    return 'location unavailable'
  }
  return formatLocation(
    props.chunk.location.new.path,
    props.chunk.location.new.start_line,
    props.chunk.location.new.end_line,
  )
})

const editorHref = computed(() => {
  if (!props.links) return ''
  return props.editor === 'cursor' ? props.links.cursor : props.links.vscode
})

const editorName = computed(() => (props.editor === 'cursor' ? 'Cursor' : 'VS Code'))

async function doCopy(text: string, label: string) {
  const ok = await copyText(text)
  if (ok) {
    copiedLabel.value = label
    window.setTimeout(() => {
      if (copiedLabel.value === label) copiedLabel.value = ''
    }, 1500)
  }
}
</script>

<template>
  <main class="viewer">
    <div v-if="!chunk" class="empty-state">Select a section or chunk to inspect its diff.</div>
    <template v-else>
      <div class="viewer-header">
        <div class="viewer-title-row">
          <div class="viewer-id-group">
            <span class="chunk-id">{{ chunk.chunk_id }}</span>
            <span class="viewer-path">{{ chunk.path }}</span>
            <span v-if="chunk.old_path && chunk.old_path !== chunk.path" class="viewer-oldpath">
              (from {{ chunk.old_path }})
            </span>
          </div>
          <div class="viewer-actions">
            <button
              type="button"
              class="btn"
              :class="{ 'btn-active': selected }"
              @click="emit('toggle-select', chunk.chunk_id)"
            >
              {{ selected ? 'Selected for Rework' : 'Select for Rework' }}
            </button>
            <button
              type="button"
              class="btn"
              @click="doCopy(chunk.path, 'path')"
            >
              {{ copiedLabel === 'path' ? 'Copied' : 'Copy Path' }}
            </button>
            <button
              type="button"
              class="btn"
              @click="doCopy(locationLabel, 'loc')"
            >
              {{ copiedLabel === 'loc' ? 'Copied' : 'Copy Location' }}
            </button>
            <a
              v-if="editorHref"
              class="btn btn-primary"
              :href="editorHref"
            >
              Open in {{ editorName }}
            </a>
            <span v-else class="btn btn-disabled" title="No current source location available">
              Open unavailable
            </span>
          </div>
        </div>

        <div class="viewer-meta-row">
          <span v-if="chunk.symbol" class="meta-chip">symbol: <strong>{{ chunk.symbol }}</strong></span>
          <span class="meta-chip">kind: <strong>{{ chunk.kind }}</strong></span>
          <span class="meta-chip">change: <strong>{{ chunk.change_type }}</strong></span>
          <span class="meta-chip">language: <strong>{{ chunk.language }}</strong></span>
          <span class="badge" :class="`map-${chunk.mapping_status}`">{{ chunk.mapping_status }}</span>
          <span class="meta-location">{{ locationLabel }}</span>
        </div>

        <div v-if="section" class="viewer-section-note">
          <strong>{{ section.title }}:</strong> {{ section.summary }}
        </div>

        <div v-if="chunk.mapping_reason" class="notice">
          {{ chunk.mapping_reason }}
        </div>
        <div v-if="chunk.truncated" class="notice">
          Content was truncated due to size limits.
        </div>
      </div>

      <div v-if="chunk.is_binary" class="empty-state">
        Binary file ({{ chunk.path }}) — diff preview is not available.
      </div>
      <div v-else-if="chunk.diff_hunks.length === 0" class="empty-state">
        No textual diff hunks recorded (e.g. rename-only or empty file).
      </div>
      <div v-else class="diff-container">
        <div v-for="(hunk, hIdx) in chunk.diff_hunks" :key="hIdx" class="diff-hunk">
          <div class="hunk-header">
            {{ hunk.header || `@@ -${hunk.old_start},${hunk.old_count} +${hunk.new_start},${hunk.new_count} @@` }}
          </div>
          <table class="diff-table">
            <tbody>
              <tr
                v-for="(line, lIdx) in hunk.lines"
                :key="lIdx"
                :class="`line-${line.type}`"
              >
                <td class="ln">{{ line.old_line || '' }}</td>
                <td class="ln">{{ line.new_line || '' }}</td>
                <td class="sign">
                  {{ line.type === 'added' ? '+' : line.type === 'removed' ? '-' : ' ' }}
                </td>
                <!-- eslint-disable-next-line vue/no-v-html -->
                <td class="code"><code v-html="highlightLine(line.code, chunk.language)"></code></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </main>
</template>
