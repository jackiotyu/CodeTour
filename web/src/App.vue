<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Chunk, ReportPayload, Section } from './types/report'
import HeaderBar from './components/HeaderBar.vue'
import StorySidebar from './components/StorySidebar.vue'
import DiffViewer from './components/DiffViewer.vue'
import PromptDrawer from './components/PromptDrawer.vue'

const props = defineProps<{
  payload: ReportPayload
}>()

const editor = ref<'vscode' | 'cursor'>(props.payload.default_editor || 'vscode')

const chunkMap = computed<Record<string, Chunk>>(() => {
  const m: Record<string, Chunk> = {}
  for (const c of props.payload.manifest.chunks) {
    m[c.chunk_id] = c
  }
  return m
})

const firstSection = props.payload.tour.sections[0]
const activeSectionId = ref(firstSection?.section_id || '')
const activeChunkId = ref(
  firstSection?.chunk_ids[0] || props.payload.manifest.chunks[0]?.chunk_id || '',
)
const selectedChunkIds = ref<string[]>([])

const activeChunk = computed<Chunk | null>(() => chunkMap.value[activeChunkId.value] || null)

const activeSection = computed<Section | null>(() => {
  if (!activeChunkId.value) return null
  return (
    props.payload.tour.sections.find((s) => s.chunk_ids.includes(activeChunkId.value)) || null
  )
})

const activeLinks = computed(() => {
  if (!activeChunkId.value) return null
  return props.payload.editor_links?.[activeChunkId.value] || null
})

const selectedChunks = computed<Chunk[]>(() =>
  selectedChunkIds.value.map((id) => chunkMap.value[id]).filter((c): c is Chunk => Boolean(c)),
)

function selectSection(sectionId: string) {
  activeSectionId.value = sectionId
  const sec = props.payload.tour.sections.find((s) => s.section_id === sectionId)
  if (sec && sec.chunk_ids.length > 0) {
    activeChunkId.value = sec.chunk_ids[0]
  }
}

function selectChunk(chunkId: string) {
  activeChunkId.value = chunkId
  const sec = props.payload.tour.sections.find((s) => s.chunk_ids.includes(chunkId))
  if (sec) activeSectionId.value = sec.section_id
}

function toggleChunk(chunkId: string) {
  const idx = selectedChunkIds.value.indexOf(chunkId)
  if (idx >= 0) {
    selectedChunkIds.value = selectedChunkIds.value.filter((id) => id !== chunkId)
  } else {
    selectedChunkIds.value = [...selectedChunkIds.value, chunkId]
  }
}

function clearSelection() {
  selectedChunkIds.value = []
}
</script>

<template>
  <div class="app-shell">
    <HeaderBar
      :branch="payload.manifest.repository.branch"
      :scope="payload.manifest.repository.scope"
      :stats="payload.manifest.stats"
      :freshness="payload.freshness"
      :editor="editor"
      @update:editor="editor = $event"
    />

    <div class="workspace">
      <StorySidebar
        :overview="payload.tour.overview"
        :sections="payload.tour.sections"
        :risks="payload.tour.risks"
        :questions="payload.tour.questions"
        :chunk-map="chunkMap"
        :active-section-id="activeSectionId"
        :active-chunk-id="activeChunkId"
        :selected-chunk-ids="selectedChunkIds"
        @select-section="selectSection"
        @select-chunk="selectChunk"
        @toggle-chunk="toggleChunk"
      />

      <DiffViewer
        :chunk="activeChunk"
        :section="activeSection"
        :links="activeLinks"
        :editor="editor"
        :selected="activeChunkId ? selectedChunkIds.includes(activeChunkId) : false"
        @toggle-select="toggleChunk"
      />
    </div>

    <PromptDrawer :selected-chunks="selectedChunks" @clear="clearSelection" />
  </div>
</template>
