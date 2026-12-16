// @vitest-environment happy-dom
//
// SPEC-0024: the temperature gauges' tones, bands, notch and count-up.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive, type App } from 'vue'

import { i18n } from '@/i18n'

import TempGauges, { type TempGauge } from './TempGauges.vue'

type IOCallback = (entries: Array<{ isIntersecting: boolean; intersectionRatio: number }>) => void
let observed: IOCallback | null = null
class FakeIO {
  constructor(cb: IOCallback) {
    observed = cb
  }
  observe() {}
  disconnect() {}
}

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

const g = (x: Partial<TempGauge>): TempGauge => ({ id: 'x', name: 'X', celsius: 50, peak: null, ...x })
function mount(state: { gauges: TempGauge[] }) {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp({ render: () => h(TempGauges, { gauges: state.gauges }) })
  app.use(i18n)
  app.mount(el)
  return el
}
const num = (el: HTMLElement, id: string) =>
  Number(el.querySelector(`[data-temp="${id}"] [data-temp-num]`)!.textContent)
const enter = () => observed!([{ isIntersecting: true, intersectionRatio: 0.5 }])
const leave = () => observed!([{ isIntersecting: false, intersectionRatio: 0 }])
async function run(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await nextTick()
}

describe('TempGauges', () => {
  it('colours by the warning and critical levels, and draws the bands it has', async () => {
    const el = mount({
      gauges: [
        g({ id: 'cool', celsius: 73, warning: 84, critical: 100 }),
        g({ id: 'warm', celsius: 88, warning: 84, critical: 100 }),
        g({ id: 'hot', celsius: 94, warning: 85, critical: 92 }),
        g({ id: 'crit-only', celsius: 50, critical: 80 }),
        g({ id: 'none', celsius: 74 }),
      ],
    })
    enter()
    await run(1000)
    const tone = (id: string) => el.querySelector(`[data-temp="${id}"]`)!.getAttribute('data-tone')
    expect(['cool', 'warm', 'hot', 'crit-only', 'none'].map(tone)).toEqual([
      'ok',
      'warn',
      'danger',
      'ok',
      'ok',
    ])
    const bands = (id: string) =>
      [...el.querySelectorAll(`[data-temp="${id}"] [data-temp-band]`)].map((b) =>
        b.getAttribute('data-temp-band'),
      )
    expect(bands('cool')).toEqual(['warn']) // the critical level is the scale's end
    expect(bands('hot')).toEqual(['warn', 'critical'])
    expect(bands('crit-only')).toEqual(['critical'])
    expect(bands('none')).toEqual([])
    expect(el.querySelector('[data-temp="hot"] [role="meter"]')!.getAttribute('aria-valuenow')).toBe('94')
  })

  it('fills the arc at 100 °C but shows the real reading, and notches the 24-hour highest', async () => {
    const el = mount({
      gauges: [g({ id: 'over', celsius: 112, peak: 115 }), g({ id: 'notch', celsius: 40, peak: 79 })],
    })
    enter()
    await run(1000)
    expect(num(el, 'over')).toBe(112)
    // A full arc ends at the 100 °C end, like the track.
    const end = (d: string) => d.split(' ').slice(-2).join(' ')
    expect(end(el.querySelector('[data-temp="over"] [data-temp-arc]')!.getAttribute('d')!)).toBe(
      end(el.querySelector('[data-temp="over"] .track')!.getAttribute('d')!),
    )
    expect(el.querySelector('[data-temp="notch"] [data-temp-peak]')).not.toBeNull()
    expect(el.querySelector('[data-temp="notch"]')!.textContent).toContain('24 小时最高 79 °C')
  })

  it('counts up on entering, replays after leaving, and only moves on new readings', async () => {
    const state = reactive({ gauges: [g({ id: 'cpu', celsius: 70 })] })
    const el = mount(state)
    await nextTick()
    expect(num(el, 'cpu')).toBe(0)
    expect(el.querySelector('[data-temp-arc]')).toBeNull()
    enter()
    await run(200)
    const mid = num(el, 'cpu')
    expect(mid).toBeGreaterThan(0)
    expect(mid).toBeLessThan(70)
    await run(1000)
    expect(num(el, 'cpu')).toBe(70)
    state.gauges = [g({ id: 'cpu', celsius: 72 })]
    await nextTick()
    expect(num(el, 'cpu')).toBe(72) // the number changes at once
    leave()
    await nextTick()
    expect(num(el, 'cpu')).toBe(0)
    enter()
    await run(100)
    expect(num(el, 'cpu')).toBeLessThan(72)
  })

  it('shows the final values at once with reduced motion', async () => {
    reduce = true
    const el = mount({ gauges: [g({ id: 'cpu', celsius: 70 })] })
    enter()
    await nextTick()
    expect(num(el, 'cpu')).toBe(70)
    expect(el.querySelector('[data-temp-arc]')).not.toBeNull()
  })
})
