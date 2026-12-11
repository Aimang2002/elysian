// @vitest-environment happy-dom
//
// HostChart: stacked series with bands, a dashed reference line, the
// legend, gaps kept as null, the empty text, and no instance left behind.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive, type App } from 'vue'

const fakes = vi.hoisted(() => ({ instances: [] as unknown[] }))

vi.mock('uplot', () => {
  class FakeUPlot {
    over = document.createElement('div')
    width = 400
    cursor = {}
    setData = vi.fn()
    setSize = vi.fn()
    redraw = vi.fn()
    destroy = vi.fn()
    setCursor = vi.fn()
    valToPos = vi.fn(() => 10)
    constructor(
      public opts: Record<string, unknown>,
      public data: unknown[],
    ) {
      fakes.instances.push(this)
    }
  }
  return { default: FakeUPlot }
})

import { i18n } from '@/i18n'

import HostChart, { type ChartLine } from './HostChart.vue'

type Fake = {
  opts: {
    series: Array<{ label?: string; dash?: number[]; fill?: unknown; spanGaps?: boolean }>
    bands: Array<{ series: [number, number] }>
    scales: { y: { range: (u: unknown, min: number, max: number) => [number, number] } }
  }
  data: Array<Array<number | null>>
  setData: ReturnType<typeof vi.fn>
  destroy: ReturnType<typeof vi.fn>
}

let app: App | null = null
afterEach(() => {
  app?.unmount()
  app = null
  fakes.instances.length = 0
  document.body.innerHTML = ''
})

function mount(props: Record<string, unknown>): HTMLElement {
  const el = document.createElement('div')
  Object.defineProperty(el, 'clientWidth', { value: 600 })
  document.body.append(el)
  app = createApp({ render: () => h(HostChart, props as never) }).use(i18n)
  app.mount(el)
  return el
}

const lines = (): ChartLine[] => [
  { key: 'used', label: '已用', values: [10, null, 12], color: 1 },
  { key: 'cache', label: '缓存', values: [3, 3, 3], color: 2 },
  { key: 'free', label: '可用', values: [3, 4, 1], color: 4 },
  { key: 'total', label: '总量', values: [16, 16, 16], color: 'ref' },
]

describe('HostChart', () => {
  it('stacks with bands between the layers, draws the total dashed, and names every series', async () => {
    const el = mount({ times: [1, 2, 3], lines: lines(), unit: 'bytes', stacked: true, label: '内存' })
    await nextTick()
    const f = fakes.instances[0] as Fake
    expect(f.opts.series.map((s) => s.label)).toEqual([undefined, '已用', '缓存', '可用', '总量'])
    // Running sums; a null in a column breaks every layer above it.
    expect(f.data[1]).toEqual([10, null, 12])
    expect(f.data[2]).toEqual([13, null, 15])
    expect(f.data[3]).toEqual([16, null, 16])
    expect(f.data[4]).toEqual([16, 16, 16])
    expect(f.opts.bands.map((b) => b.series)).toEqual([
      [2, 1],
      [3, 2],
    ])
    expect(f.opts.series[4]!.dash).toEqual([6, 4])
    expect(f.opts.series[4]!.fill).toBeUndefined()
    expect(f.opts.series.slice(1).every((s) => s.spanGaps === false)).toBe(true)
    expect([...el.querySelectorAll('[data-legend]')].map((x) => x.textContent)).toEqual([
      '已用',
      '缓存',
      '可用',
      '总量',
    ])
  })

  it('draws one legend entry alone when pressed and everything again when pressed twice', async () => {
    const props = reactive<Record<string, unknown>>({
      times: [1, 2, 3],
      lines: lines(),
      unit: 'bytes',
      stacked: true,
      label: '内存',
    })
    const el = document.createElement('div')
    Object.defineProperty(el, 'clientWidth', { value: 600 })
    document.body.append(el)
    app = createApp({ render: () => h(HostChart, props as never) }).use(i18n)
    app.mount(el)
    await nextTick()
    const cache = el.querySelector<HTMLButtonElement>('[data-legend="cache"]')!
    cache.click()
    await nextTick()
    await nextTick()
    let f = fakes.instances.at(-1) as Fake
    expect(f.opts.series.map((s) => s.label)).toEqual([undefined, '缓存'])
    // Its own values, not the running sum it had on the stack.
    expect(f.data[1]).toEqual([3, 3, 3])
    expect(cache.getAttribute('aria-pressed')).toBe('true')
    expect(el.querySelector('[data-legend="used"]')!.classList.contains('dim')).toBe(true)
    cache.click()
    await nextTick()
    await nextTick()
    f = fakes.instances.at(-1) as Fake
    expect(f.opts.series).toHaveLength(5)
    expect(cache.getAttribute('aria-pressed')).toBe('false')
    // A focused line that goes away lets everything back.
    cache.click()
    await nextTick()
    props.lines = lines().filter((l) => l.key !== 'cache')
    await nextTick()
    await nextTick()
    f = fakes.instances.at(-1) as Fake
    expect(f.opts.series.map((s) => s.label)).toEqual([undefined, '已用', '可用', '总量'])
  })

  it('caps a percentage axis at 100 and has no legend for one series', async () => {
    const el = mount({
      times: [1, 2],
      lines: [{ key: 'u', label: 'CPU', values: [40, 97], color: 1 }],
      unit: 'percent',
      label: 'CPU',
    })
    await nextTick()
    const f = fakes.instances[0] as Fake
    expect(f.opts.scales.y.range(null, 0, 97)).toEqual([0, 100])
    expect(el.querySelector('[data-chart-legend]')).toBeNull()
  })

  it('says what the caller asks while there is no value, and builds when data arrives', async () => {
    const props = reactive<Record<string, unknown>>({
      times: [1, 2],
      lines: [{ key: 'u', label: 'CPU', values: [null, null], color: 1 }],
      unit: 'percent',
      label: 'CPU',
      emptyText: '采集中',
    })
    const el = document.createElement('div')
    document.body.append(el)
    app = createApp({ render: () => h(HostChart, props as never) }).use(i18n)
    app.mount(el)
    await nextTick()
    expect(el.querySelector('[data-chart-empty]')!.textContent!.trim()).toBe('采集中')
    expect(fakes.instances).toHaveLength(0)
    props.lines = [{ key: 'u', label: 'CPU', values: [null, 5], color: 1 }]
    await nextTick()
    await nextTick()
    expect(fakes.instances).toHaveLength(1)
    app.unmount()
    app = null
    expect((fakes.instances[0] as Fake).destroy).toHaveBeenCalled()
  })
})
