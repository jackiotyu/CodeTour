import type { ReportPayload } from '../types/report'

export function loadEmbeddedPayload(): ReportPayload | null {
  const el = document.getElementById('codetour-data')
  if (!el || !el.textContent) return null
  const raw = el.textContent.trim()
  if (!raw || raw === '__CODETOUR_DATA__') return null
  return JSON.parse(raw) as ReportPayload
}

export function formatLocation(path: string, start?: number, end?: number): string {
  if (!start) return path
  if (!end || end === start) return `${path}:${start}`
  return `${path}:${start}-${end}`
}

export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fall through to execCommand fallback for file:// pages.
    }
  }
  const ta = document.createElement('textarea')
  ta.value = text
  ta.style.position = 'fixed'
  ta.style.left = '-9999px'
  document.body.appendChild(ta)
  ta.select()
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  }
  document.body.removeChild(ta)
  return ok
}
