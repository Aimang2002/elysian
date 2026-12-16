// @vitest-environment happy-dom
//
// SPEC-0023: disk columns, and the count-up when the card scrolls into view.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive, type App } from 'vue'

import DiskColumns, { type DiskColumn } from './DiskColumns.vue'
import src from './DiskColumns.vue?raw'

type IOCallback = (entries: Array<{ isIntersecting: boolean; intersectionRatio: number }>) => void
let observed: IOCallback | null = null
class FakeIO {
  constructor(cb: IOCallback) {
    observed = cb
  }
  observe() {}
  disconnect() {}
}

const disk = (mount: string, percent: number): DiskColumn => ({
  mount,
  device: `/dev/${mount.length}`,
  fstype: 'ext4',
  used_bytes: percent * 2 ** 30,
  total_bytes: 100 * 2 ** 30,
  percent,
})

let app: App | null = null
let reduce = false
beforeEach(() => {
  observed = null
  reduce = false
  vi.stubGlobal('IntersectionObserver', FakeIO)
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: reduce && q.includes('reduce') }))
  vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame', 'performance'] })
})
afterEach(() => {
  app?.unmount()
  app = null
  vi.useRealTimers()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

function mount(state: { disks: DiskColumn[] }) {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp({ render: () => h(DiskColumns, { disks: state.disks, warning: 90, critical: 95 }) })
  app.mount(el)
  return el
}
const pct = (el: HTMLElement, m: string) =>
  el.querySelector(`[data-disk="${m}"] [data-disk-pct]`)!.textContent
const fillH = (el: HTMLElement, m: string) =>
  Number(el.querySelector(`[data-disk="${m}"] [data-disk-fill]`)!.getAttribute('height'))
const enter = () => observed!([{ isIntersecting: true, intersectionRatio: 0.5 }])
const leave = () => observed!([{ isIntersecting: false, intersectionRatio: 0 }])
async function run(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await nextTick()
}

describe('DiskColumns', () => {
  it('colours by the thresholds and labels each column', async () => {
    const el = mount({ disks: [disk('/', 50), disk('/a', 91), disk('/b', 96)] })
    enter()
    await run(1000)
    expect(
      ['/', '/a', '/b'].map((m) => el.querySelector(`[data-disk="${m}"]`)!.getAttribute('data-tone')),
    ).toEqual(['ok', 'warn', 'danger'])
    const col = el.querySelector('[data-disk="/"]')!
    expect(col.querySelector('[role="meter"]')!.getAttribute('aria-valuenow')).toBe('50')
    expect(col.textContent).toContain('50.0 GiB / 100 GiB')
    expect(pct(el, '/')).toBe('50.0%')
    expect(fillH(el, '/')).toBeCloseTo(85)
  })

  it('counts up from 0 on entering, and again after leaving and coming back', async () => {
    const el = mount({ disks: [disk('/', 80)] })
    expect(pct(el, '/')).toBe('0.0%')
    enter()
    await run(300)
    const mid = parseFloat(pct(el, '/')!)
    expect(mid).toBeGreaterThan(0)
    expect(mid).toBeLessThan(80)
    // Number and height come from one tween.
    expect(fillH(el, '/')).toBeCloseTo((mid / 100) * 170, 0)
    await run(800)
    expect(pct(el, '/')).toBe('80.0%')
    leave()
    await nextTick()
    expect(pct(el, '/')).toBe('0.0%')
    enter()
    await run(300)
    expect(parseFloat(pct(el, '/')!)).toBeLessThan(80)
  })

  it('moves only the column on new values once counted', async () => {
    const state = reactive({ disks: [disk('/', 40)] })
    const el = mount(state)
    enter()
    await run(1000)
    state.disks = [disk('/', 60)]
    await nextTick()
    await run(100)
    expect(pct(el, '/')).toBe('60.0%')
    expect(fillH(el, '/')).toBeGreaterThan(0.4 * 170)
    expect(fillH(el, '/')).toBeLessThan(0.6 * 170)
    await run(600)
    expect(fillH(el, '/')).toBeCloseTo(0.6 * 170)
  })

  it('shows the final values at once under reduced motion', async () => {
    reduce = true
    const el = mount({ disks: [disk('/', 70)] })
    enter()
    await nextTick()
    expect(pct(el, '/')).toBe('70.0%')
    expect(fillH(el, '/')).toBeCloseTo(0.7 * 170)
  })

  it('stops the hover motion under prefers-reduced-motion', () => {
    const at = src.lastIndexOf('prefers-reduced-motion: reduce')
    expect(src.slice(at, at + 120)).toContain('transition: none')
  })
})
