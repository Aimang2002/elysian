// @vitest-environment happy-dom
//
// The four cases ADR-0012 asks for (creation, data update without a new
// instance, recolouring on a theme change, no listeners left after
// unmounting) plus resizing and the no-data message. uPlot itself needs a
// canvas, which happy-dom does not have, so it is replaced by a recorder.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, reactive, type App } from 'vue'

const fakes = vi.hoisted(() => ({ instances: [] as unknown[] }))

vi.mock('uplot', () => {
  class FakeUPlot {
    over = document.createElement('div')
    width = 400
    cursor: { left?: number; idx?: number | null } = {}
    setData = vi.fn()
    setSize = vi.fn()
    redraw = vi.fn()
    destroy = vi.fn()
    setCursor = vi.fn()
    valToPos = vi.fn(() => 10)
    addSpy = vi.spyOn(this.over, 'addEventListener')
    removeSpy = vi.spyOn(this.over, 'removeEventListener')
    constructor(
      public opts: Record<string, unknown>,
      public data: unknown[],
      public target: HTMLElement,
    ) {
      fakes.instances.push(this)
    }
  }
  return { default: FakeUPlot }
})

import { i18n } from '@/i18n'
import { useTheme } from '@/theme/useTheme'

import MetricChart from './MetricChart.vue'

type Fake = {
  opts: {
    series: Array<{
      stroke?: () => string
      fill?: () => string
      spanGaps?: boolean
      points?: { show: boolean; size: number; filter: (u: { data: unknown[] }, i: number) => number[] }
    }>
    scales: { y: { range: (u: unknown, min: number, max: number) => [number, number] } }
    axes: unknown[]
    legend: { show: boolean }
  }
  data: unknown[][]
  setData: ReturnType<typeof vi.fn>
  setSize: ReturnType<typeof vi.fn>
  redraw: ReturnType<typeof vi.fn>
  destroy: ReturnType<typeof vi.fn>
  addSpy: ReturnType<typeof vi.fn>
  removeSpy: ReturnType<typeof vi.fn>
}
const created = () => fakes.instances as Fake[]

let app: App | null = null
let observers: Array<{ cb: ResizeObserverCallback; disconnect: ReturnType<typeof vi.fn> }> = []

const props = reactive({
  series: { times: [1000, 1010, 1020], values: [1, 2, null] as Array<number | null> },
  unit: '%' as '%' | 'MB',
  label: 'NapCat CPU',
  range: '1h' as const,
})

function mount(): HTMLElement {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp({ render: () => h(MetricChart, props) }).use(i18n)
  app.mount(el)
  return el
}
import { h } from 'vue'

beforeEach(() => {
  fakes.instances.length = 0
  observers = []
  props.series = { times: [1000, 1010, 1020], values: [1, 2, null] }
  localStorage.clear()
  vi.stubGlobal(
    'ResizeObserver',
    class {
      disconnect = vi.fn()
      constructor(public cb: ResizeObserverCallback) {
        observers.push(this)
      }
      observe() {}
      unobserve() {}
    },
  )
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 480 })
  document.documentElement.style.setProperty('--series-1', 'night-line')
  document.documentElement.style.setProperty('--series-1-fill', 'night-fill')
  useTheme().set('dark')
})
afterEach(() => {
  app?.unmount()
  app = null
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('MetricChart', () => {
  it('creates one uPlot with a single series, no legend, one y axis and the data as given', async () => {
    mount()
    await nextTick()
    expect(created()).toHaveLength(1)
    const u = created()[0]!
    expect(u.opts.series).toHaveLength(2) // the x series and ONE value series
    expect(u.opts.legend.show).toBe(false)
    expect(u.opts.axes).toHaveLength(2) // x and one y axis, never a second y
    expect(u.data).toEqual([
      [1000, 1010, 1020],
      [1, 2, null],
    ])
    // The line breaks at a missing sample instead of interpolating.
    expect(u.opts.series[1]!.spanGaps).toBe(false)
    // The y axis starts at zero and ends at a tidy number above the data.
    expect(u.opts.scales.y.range(null, 0, 2)).toEqual([0, 2.5])
    expect(u.opts.scales.y.range(null, 0, 0)).toEqual([0, 1])
  })

  it('draws a sample with no neighbour as a point, and hides the crosshair while the pointer is away', async () => {
    mount()
    await nextTick()
    const u = created()[0]!
    const pts = u.opts.series[1]!.points!
    expect(pts.show).toBe(true)
    expect(pts.size).toBeGreaterThanOrEqual(4)
    // [1, null, 2, 3, null, 4]: the first and the last stand alone.
    expect(pts.filter({ data: [[], [1, null, 2, 3, null, 4]] }, 1)).toEqual([0, 5])
    // The cursor hook switches the crosshair on only while the pointer is over the plot.
    const hook = (u.opts as unknown as { hooks: { setCursor: Array<(p: unknown) => void> } }).hooks
      .setCursor[0]!
    const over = document.createElement('div')
    hook({ over, cursor: { left: -10, idx: null }, width: 400 })
    expect(over.classList.contains('on')).toBe(false)
    hook({ over, cursor: { left: 40, idx: 1 }, width: 400, valToPos: () => 5 })
    expect(over.classList.contains('on')).toBe(true)
    hook({ over, cursor: { left: -10, idx: null }, width: 400 })
    expect(over.classList.contains('on')).toBe(false)
  })

  it('names itself for assistive technology and draws nothing but a message when there is no data', async () => {
    props.series = { times: [], values: [] }
    const el = mount()
    await nextTick()
    expect(created()).toHaveLength(0)
    expect(el.querySelector('[data-metric-chart]')!.getAttribute('aria-label')).toBe('NapCat CPU')
    expect(el.querySelector('[data-chart-empty]')!.textContent!.trim()).not.toBe('')
    // Only gaps is no data either.
    props.series = { times: [1, 2], values: [null, null] }
    await nextTick()
    expect(created()).toHaveLength(0)
    expect(el.querySelector('[data-chart-empty]')).not.toBeNull()
    // The first data builds the chart and hides the message.
    props.series = { times: [1, 2], values: [3, 4] }
    await nextTick()
    await nextTick()
    expect(created()).toHaveLength(1)
    expect(el.querySelector('[data-chart-empty]')).toBeNull()
  })

  it('replaces the data without building a new instance', async () => {
    mount()
    await nextTick()
    props.series = { times: [1000, 1010, 1020, 1030], values: [1, 2, 3, 4] }
    await nextTick()
    expect(created()).toHaveLength(1)
    expect(created()[0]!.setData).toHaveBeenCalledTimes(1)
    expect(created()[0]!.setData.mock.calls[0]![0]).toEqual([
      [1000, 1010, 1020, 1030],
      [1, 2, 3, 4],
    ])
  })

  it('recolours in place when the theme changes: same instance, new colours, a redraw', async () => {
    mount()
    await nextTick()
    const u = created()[0]!
    expect(u.opts.series[1]!.stroke!()).toBe('night-line')
    expect(u.opts.series[1]!.fill!()).toBe('night-fill')
    // The theme switch changes the variables on <html>; the chart reads them again.
    document.documentElement.style.setProperty('--series-1', 'day-line')
    document.documentElement.style.setProperty('--series-1-fill', 'day-fill')
    useTheme().set('light')
    await nextTick()
    await nextTick()
    expect(created()).toHaveLength(1)
    expect(u.redraw).toHaveBeenCalled()
    expect(u.opts.series[1]!.stroke!()).toBe('day-line')
    expect(u.opts.series[1]!.fill!()).toBe('day-fill')
  })

  it('follows its container: a width change resizes the same instance', async () => {
    mount()
    await nextTick()
    observers[0]!.cb(
      [{ contentRect: { width: 733.4 } } as ResizeObserverEntry],
      observers[0] as unknown as ResizeObserver,
    )
    expect(created()).toHaveLength(1)
    expect(created()[0]!.setSize).toHaveBeenCalledWith({ width: 733, height: 200 })
  })

  it('leaves nothing behind when it is unmounted: instance destroyed, observer disconnected, listeners removed', async () => {
    mount()
    await nextTick()
    const u = created()[0]!
    expect(u.addSpy.mock.calls.length).toBeGreaterThan(0)
    app!.unmount()
    app = null
    expect(u.destroy).toHaveBeenCalledTimes(1)
    expect(observers[0]!.disconnect).toHaveBeenCalledTimes(1)
    // Every listener added to the plot area is removed again.
    const added = u.addSpy.mock.calls.map((c) => c[0] as string).sort()
    const removed = u.removeSpy.mock.calls.map((c) => c[0] as string).sort()
    expect(removed).toEqual(added)
    // A theme change after that must not touch the destroyed chart.
    useTheme().set('light')
    await nextTick()
    expect(u.redraw).not.toHaveBeenCalled()
  })
})
