import type { Chunk } from '../types/report'
import { formatLocation } from './data'

export function buildReworkPrompt(chunks: Chunk[], feedback: string): string {
  if (chunks.length === 0) return ''

  const lines: string[] = [
    'Please review and rework the following code changes selected during CodeTour review:',
    '',
  ]

  for (const c of chunks) {
    const loc =
      c.mapping_status !== 'unavailable' && c.location.new
        ? formatLocation(c.location.new.path, c.location.new.start_line, c.location.new.end_line)
        : c.location.old
          ? `${formatLocation(c.location.old.path, c.location.old.start_line, c.location.old.end_line)} (old/unavailable)`
          : `${c.path} (location unavailable)`
    const sym = c.symbol ? ` \`${c.symbol}\`` : ''
    lines.push(`- [${c.chunk_id}] ${c.kind}${sym} (${c.change_type}) — ${loc}`)
  }

  const trimmed = feedback.trim()
  if (trimmed) {
    lines.push('')
    lines.push('Requested changes:')
    lines.push(trimmed)
  } else {
    lines.push('')
    lines.push('Requested changes:')
    lines.push('- Explain your changes, check edge cases, and keep the diff minimal.')
  }

  return lines.join('\n')
}
