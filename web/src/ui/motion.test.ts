// @vitest-environment happy-dom
//
// SPEC-0021: which status dots breathe, the seal's heartbeat states, and
// that every motion stops under prefers-reduced-motion.
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h, type App } from 'vue'

import resourcesSrc from '@/pages/ResourcesPage.vue?raw'
import layoutSrc from '@/shell/AppLayout.vue?raw'
import SealLogo from '@/shell/SealLogo.vue'
import sealSrc from '@/shell/SealLogo.vue?raw'

import StatusDot from './StatusDot.vue'
import dotSrc from './StatusDot.vue?raw'

let app: App | null = null
afterEach(() => {
  app?.unmount()
  app = null
  document.body.innerHTML = ''
})

function mount(comp: unknown, props: Record<string, unknown>): HTMLElement {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp({ render: () => h(comp as never, props as never) })
  app.mount(el)
  return el
}

describe('motion', () => {
  it('lets warn and danger dots breathe, never the others', () => {
    for (const [tone, breathes] of [
      ['ok', false],
      ['warn', true],
      ['danger', true],
      ['busy', false],
      ['muted', false],
    ] as const) {
      const el = mount(StatusDot, { tone })
      expect(el.querySelector('.dot')!.classList.contains('breathe'), tone).toBe(breathes)
      app!.unmount()
      app = null
    }
  })

  it('beats while live, rests dimmed when off, and is still without pulse', () => {
    expect(mount(SealLogo, { pulse: 'live' }).querySelector('svg')!.classList.contains('pulse-live')).toBe(
      true,
    )
    app!.unmount()
    expect(mount(SealLogo, { pulse: 'off' }).querySelector('svg')!.classList.contains('pulse-off')).toBe(true)
    app!.unmount()
    const still = mount(SealLogo, {}).querySelector('svg')!
    expect(still.getAttribute('class') ?? '').not.toMatch(/pulse/)
  })

  it('stops every motion under prefers-reduced-motion', () => {
    for (const [file, text, rule] of [
      ['StatusDot.vue', dotSrc, '.breathe'],
      ['SealLogo.vue', sealSrc, '.pulse-live .dot'],
      ['ResourcesPage.vue', resourcesSrc, '.fill'],
      ['AppLayout.vue', layoutSrc, '.main[data-enter] :deep(.card)'],
    ] as const) {
      const at = text.lastIndexOf('prefers-reduced-motion: reduce')
      expect(at, file).toBeGreaterThan(0)
      expect(text.slice(at, at + 200), file).toContain(rule)
    }
  })
})
