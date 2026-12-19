<script setup lang="ts">
import type { Chunk, Question, Risk, Section } from '../types/report'

const props = defineProps<{
  overview: string
  sections: Section[]
  risks: Risk[]
  questions: Question[]
  chunkMap: Record<string, Chunk>
  activeSectionId: string
  activeChunkId: string
  selectedChunkIds: string[]
}>()

const emit = defineEmits<{
  (e: 'select-section', sectionId: string): void
  (e: 'select-chunk', chunkId: string): void
  (e: 'toggle-chunk', chunkId: string): void
}>()

function basename(p: string): string {
  const parts = p.split('/')
  return parts[parts.length - 1] || p
}

function isChecked(id: string): boolean {
  return props.selectedChunkIds.includes(id)
}

function padIndex(i: number): string {
  return String(i + 1).padStart(2, '0')
}
</script>

<template>
  <aside class="sidebar">
    <div class="sidebar-block overview-block">
      <div class="sidebar-label">Overview</div>
      <p class="overview-text">{{ overview }}</p>
    </div>

    <div class="sidebar-block">
      <div class="sidebar-label">Review Story</div>
      <div
        v-for="(sec, idx) in sections"
        :key="sec.section_id"
        class="section-card"
        :class="{ active: activeSectionId === sec.section_id }"
      >
        <button
          type="button"
          class="section-header"
          @click="emit('select-section', sec.section_id)"
        >
          <span class="section-num">{{ padIndex(idx) }}</span>
          <span class="section-title">{{ sec.title }}</span>
          <span class="badge" :class="`conf-${sec.confidence}`">{{ sec.confidence }}</span>
        </button>
        <p class="section-summary">{{ sec.summary }}</p>

        <ul class="chunk-list">
          <li
            v-for="cid in sec.chunk_ids"
            :key="cid"
            class="chunk-item"
            :class="{ active: activeChunkId === cid }"
          >
            <input
              type="checkbox"
              class="chunk-check"
              :checked="isChecked(cid)"
              :aria-label="`Select chunk ${cid}`"
              @change="emit('toggle-chunk', cid)"
            />
            <button
              type="button"
              class="chunk-btn"
              @click="emit('select-chunk', cid)"
            >
              <span class="chunk-main">
                <span class="chunk-sym">
                  {{ chunkMap[cid]?.symbol || basename(chunkMap[cid]?.path || cid) }}
                </span>
                <span class="chunk-file">{{ basename(chunkMap[cid]?.path || cid) }}</span>
              </span>
              <span class="chunk-meta">
                <span class="tag">{{ chunkMap[cid]?.kind || 'chunk' }}</span>
                <span class="tag" :class="`chg-${chunkMap[cid]?.change_type || 'modified'}`">
                  {{ chunkMap[cid]?.change_type || 'modified' }}
                </span>
                <span
                  v-if="chunkMap[cid]?.mapping_status && chunkMap[cid]?.mapping_status !== 'exact'"
                  class="tag tag-warn"
                >
                  {{ chunkMap[cid]?.mapping_status }}
                </span>
              </span>
            </button>
          </li>
        </ul>
      </div>
    </div>

    <div class="sidebar-block">
      <div class="sidebar-label">Potential Risks ({{ risks.length }})</div>
      <p v-if="risks.length === 0" class="muted-note">
        No specific risk priorities flagged. This does not guarantee the code is risk-free.
      </p>
      <div
        v-for="risk in risks"
        :key="risk.risk_id"
        class="risk-card"
        :class="`sev-border-${risk.severity}`"
      >
        <div class="risk-top">
          <span class="badge" :class="`sev-${risk.severity}`">{{ risk.severity }}</span>
          <span class="badge badge-neutral">{{ risk.category }}</span>
        </div>
        <div class="risk-title">{{ risk.title }}</div>
        <p class="risk-desc">{{ risk.description }}</p>
        <p class="risk-check"><strong>Check:</strong> {{ risk.suggested_check }}</p>
        <div class="evidence-row">
          <button
            v-for="cid in risk.chunk_ids"
            :key="cid"
            type="button"
            class="evidence-btn"
            @click="emit('select-chunk', cid)"
          >
            {{ cid }}
          </button>
        </div>
      </div>
    </div>

    <div v-if="questions.length > 0" class="sidebar-block">
      <div class="sidebar-label">Open Questions ({{ questions.length }})</div>
      <div v-for="(q, idx) in questions" :key="q.question_id || idx" class="question-card">
        <p class="question-text">{{ q.question }}</p>
        <div v-if="q.chunk_ids && q.chunk_ids.length" class="evidence-row">
          <button
            v-for="cid in q.chunk_ids"
            :key="cid"
            type="button"
            class="evidence-btn"
            @click="emit('select-chunk', cid)"
          >
            {{ cid }}
          </button>
        </div>
      </div>
    </div>
  </aside>
</template>
