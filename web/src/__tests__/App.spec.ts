import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import App from '../App.vue'
import type { ReportPayload } from '../types/report'

function makePayload(overrides?: Partial<ReportPayload>): ReportPayload {
  return {
    generated_at: '2026-01-01T00:00:00Z',
    default_editor: 'vscode',
    freshness: { is_stale: false },
    manifest: {
      schema_version: '1.0',
      generated_at: '2026-01-01T00:00:00Z',
      repository: { branch: 'main', scope: 'worktree', languages: ['typescript', 'go'] },
      stats: {
        files_total: 2,
        chunks_total: 2,
        exact_chunks: 1,
        fallback_chunks: 0,
        unavailable_chunks: 1,
        binary_files: 0,
        unsupported_files: 0,
      },
      files: [],
      chunks: [
        {
          chunk_id: 'c_0001',
          path: 'src/auth.ts',
          language: 'typescript',
          kind: 'function',
          symbol: 'createSession',
          change_type: 'modified',
          mapping_status: 'exact',
          is_binary: false,
          truncated: false,
          location: {
            new: { path: 'src/auth.ts', start_line: 10, end_line: 15 },
          },
          diff_hunks: [
            {
              old_start: 10,
              old_count: 1,
              new_start: 10,
              new_count: 1,
              lines: [
                { type: 'removed', old_line: 10, code: 'return oldToken()' },
                { type: 'added', new_line: 10, code: 'return newToken(user.roles)' },
              ],
            },
          ],
        },
        {
          chunk_id: 'c_0002',
          path: 'pkg/legacy.go',
          old_path: 'pkg/legacy.go',
          language: 'go',
          kind: 'function',
          symbol: 'LegacyFn',
          change_type: 'deleted',
          mapping_status: 'unavailable',
          mapping_reason: 'deleted file has no current source location',
          is_binary: false,
          truncated: false,
          location: {
            old: { path: 'pkg/legacy.go', start_line: 3, end_line: 5 },
          },
          diff_hunks: [
            {
              old_start: 3,
              old_count: 1,
              new_start: 0,
              new_count: 0,
              lines: [{ type: 'removed', old_line: 3, code: 'func LegacyFn() {}' }],
            },
          ],
        },
      ],
    },
    tour: {
      schema_version: '1.0',
      overview: 'Updates auth token creation <img src=x onerror=alert(1)> and deletes legacy code.',
      sections: [
        {
          section_id: 's_001',
          title: 'Auth logic',
          summary: 'Adds roles to session token.',
          chunk_ids: ['c_0001'],
          confidence: 'high',
        },
        {
          section_id: 's_002',
          title: 'Cleanup',
          summary: 'Removes unused Go helper.',
          chunk_ids: ['c_0002'],
          confidence: 'high',
        },
      ],
      risks: [
        {
          risk_id: 'r_001',
          severity: 'medium',
          category: 'compatibility',
          title: 'Check token consumers',
          description: 'Payload changed.',
          chunk_ids: ['c_0002'],
          suggested_check: 'Inspect callers.',
          confidence: 'medium',
        },
      ],
      questions: [],
    },
    editor_links: {
      c_0001: {
        vscode: 'vscode://file/repo/src/auth.ts:10',
        cursor: 'cursor://file/repo/src/auth.ts:10',
      },
    },
    ...overrides,
  }
}

describe('CodeTour App', () => {
  it('renders overview, navigates sections/risks, and disables links for deleted chunks', async () => {
    const wrapper = mount(App, { props: { payload: makePayload() } })

    // Initial active chunk is c_0001 with Manifest line range and editor link
    expect(wrapper.find('.viewer-path').text()).toBe('src/auth.ts')
    expect(wrapper.find('.meta-location').text()).toContain('src/auth.ts:10-15')
    expect(wrapper.find('a.btn-primary').attributes('href')).toBe('vscode://file/repo/src/auth.ts:10')

    // XSS payload must be rendered as text, not an injected img element
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('.overview-text').text()).toContain('<img src=x onerror=alert(1)>')

    // Clicking second section focuses deleted chunk c_0002 and disables editor jump
    const sectionButtons = wrapper.findAll('.section-header')
    await sectionButtons[1].trigger('click')
    expect(wrapper.find('.viewer-path').text()).toBe('pkg/legacy.go')
    expect(wrapper.find('a.btn-primary').exists()).toBe(false)
    expect(wrapper.find('.btn-disabled').exists()).toBe(true)

    // Clicking risk evidence button navigates directly to evidence chunk
    await sectionButtons[0].trigger('click')
    expect(wrapper.find('.viewer-path').text()).toBe('src/auth.ts')
    await wrapper.find('.evidence-btn').trigger('click')
    expect(wrapper.find('.viewer-path').text()).toBe('pkg/legacy.go')
  })

  it('supports multi-select chunks and generates rework prompt', async () => {
    const wrapper = mount(App, { props: { payload: makePayload() } })
    const checkboxes = wrapper.findAll('input.chunk-check')
    expect(checkboxes.length).toBe(2)

    await checkboxes[0].setValue(true)
    await checkboxes[1].setValue(true)

    expect(wrapper.find('.prompt-summary').text()).toContain('2 chunk(s) selected')
    await wrapper.find('.prompt-bar-actions .btn').trigger('click')
    const preview = wrapper.find('.prompt-preview').text()
    expect(preview).toContain('[c_0001]')
    expect(preview).toContain('src/auth.ts:10-15')
    expect(preview).toContain('[c_0002]')
    expect(preview).toContain('old/unavailable')
  })

  it('clicking a chunk item displays its diff and manifest line numbers', async () => {
    const wrapper = mount(App, { props: { payload: makePayload() } })
    const chunkButtons = wrapper.findAll('button.chunk-btn')
    expect(chunkButtons.length).toBe(2)

    await chunkButtons[1].trigger('click')
    expect(wrapper.find('.viewer-path').text()).toBe('pkg/legacy.go')
    expect(wrapper.find('.meta-location').text()).toContain('pkg/legacy.go:3-5')
    expect(wrapper.find('.diff-table').text()).toContain('func LegacyFn() {}')

    await chunkButtons[0].trigger('click')
    expect(wrapper.find('.viewer-path').text()).toBe('src/auth.ts')
    expect(wrapper.find('.meta-location').text()).toContain('src/auth.ts:10-15')
    expect(wrapper.find('.diff-table').text()).toContain('return newToken(user.roles)')
  })

  it('renders stale snapshot banner when freshness.is_stale is true', () => {
    const wrapper = mount(App, {
      props: {
        payload: makePayload({
          freshness: { is_stale: true, changed_files: ['src/auth.ts'] },
        }),
      },
    })
    expect(wrapper.find('.stale-banner').exists()).toBe(true)
    expect(wrapper.find('.stale-banner').text()).toContain('src/auth.ts')
  })
})
