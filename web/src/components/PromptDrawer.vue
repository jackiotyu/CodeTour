<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Chunk } from '../types/report'
import { copyText } from '../utils/data'
import { buildReworkPrompt } from '../utils/prompt'

const props = defineProps<{
  selectedChunks: Chunk[]
}>()

const emit = defineEmits<{
  (e: 'clear'): void
}>()

const expanded = ref(false)
const feedback = ref('')
const copied = ref(false)

const promptText = computed(() => buildReworkPrompt(props.selectedChunks, feedback.value))

async function copyPrompt() {
  if (!promptText.value) return
  const ok = await copyText(promptText.value)
  if (ok) {
    copied.value = true
    window.setTimeout(() => (copied.value = false), 1500)
  }
}
</script>

<template>
  <footer v-if="selectedChunks.length > 0" class="prompt-drawer">
    <div class="prompt-bar">
      <div class="prompt-summary">
        <strong>{{ selectedChunks.length }}</strong> chunk(s) selected for rework
      </div>
      <div class="prompt-bar-actions">
        <button type="button" class="btn" @click="expanded = !expanded">
          {{ expanded ? 'Hide Prompt' : 'Edit Rework Prompt' }}
        </button>
        <button type="button" class="btn btn-primary" @click="copyPrompt">
          {{ copied ? 'Copied!' : 'Copy Prompt' }}
        </button>
        <button type="button" class="btn" @click="emit('clear')">Clear</button>
      </div>
    </div>

    <div v-if="expanded" class="prompt-body">
      <textarea
        v-model="feedback"
        class="prompt-input"
        rows="3"
        placeholder="Describe what you want the AI agent to rework for the selected chunks..."
      />
      <pre class="prompt-preview">{{ promptText }}</pre>
    </div>
  </footer>
</template>
