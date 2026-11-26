/* eslint-disable vue/one-component-per-file -- the tests mount tiny hosts for composables */
// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h, nextTick, ref, type App, type PropType } from 'vue'

vi.mock('@/api/client', () => ({ api: { unitStats: vi.fn() } }))

import { api } from '@/api/client'
import type { ChartRange } from '@/ui/chart'

import { useMetricRange, useMetrics } from './useMetrics'

const stats = vi.mocked(api.unitStats)
let app: App | null = null

/** A component that only runs `setup` (composables need a component). */
const Host = defineComponent({
  props: { setup: { type: Function as PropType<() => void>, required: true } },
  setup(p) {
    p.setup()
    return () => h('span')
  },
})

function hidden(v: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => v })
  document.dispatchEvent(new Event('visibilitychange'))
}

function mount(range: ChartRange, supported = true) {
  const r = ref<ChartRange>(range)
  const sup = ref(supported)
  let api2!: ReturnType<typeof useMetrics>
  const el = document.createElement('div')
  app = createApp(Host, {
    setup: () => {
      api2 = useMetrics(
        () => 'local/docker/web',
        r,
        () => sup.value,
      )
    },
  })
  app.use(createPinia())
  setActivePinia(createPinia())
  app.mount(el)
  return { range: r, supported: sup, get: () => api2 }
}

beforeEach(() => {
  vi.useFakeTimers()
  stats.mockReset()
  stats.mockResolvedValue({
    range: '1h',
    interval: '10s',
    samples: [
      { time: new Date().toISOString(), cpu_seconds: 1, cpu_percent: 4, rss_bytes: 2097152, processes: 1 },
    ],
  })
  hidden(false)
  localStorage.clear()
})
afterEach(() => {
  app?.unmount()
  app = null
  vi.useRealTimers()
})

describe('useMetrics', () => {
  it('loads the range at once and appends every 10 seconds for 15 minutes and 1 hour', async () => {
    const m = mount('1h')
    await vi.advanceTimersByTimeAsync(0)
    expect(stats).toHaveBeenCalledTimes(1)
    expect(stats).toHaveBeenLastCalledWith('local/docker/web', '1h')
    await vi.advanceTimersByTimeAsync(10_000)
    expect(stats).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(20_000)
    expect(stats).toHaveBeenCalledTimes(4)
    expect(m.get().cpuNow.value).toBe(4)
    expect(m.get().memoryNow.value).toBe(2)
  })

  it('refreshes every minute for 6 and 24 hours', async () => {
    mount('24h')
    await vi.advanceTimersByTimeAsync(0)
    expect(stats).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(59_000)
    expect(stats).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(stats).toHaveBeenCalledTimes(2)
  })

  it('loads the new range at once when the range changes, and changes the cadence', async () => {
    const m = mount('1h')
    await vi.advanceTimersByTimeAsync(0)
    m.range.value = '6h'
    await nextTick()
    await vi.advanceTimersByTimeAsync(0)
    expect(stats).toHaveBeenLastCalledWith('local/docker/web', '6h')
    const n = stats.mock.calls.length
    await vi.advanceTimersByTimeAsync(30_000)
    expect(stats).toHaveBeenCalledTimes(n) // no 10 s polling for 6h
  })

  it('waits while the page is hidden and refreshes when it is shown again', async () => {
    mount('1h')
    await vi.advanceTimersByTimeAsync(0)
    hidden(true)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(stats).toHaveBeenCalledTimes(1)
    hidden(false)
    await vi.advanceTimersByTimeAsync(0)
    expect(stats).toHaveBeenCalledTimes(2)
  })

  it('does not ask for a unit that reports no resource usage', async () => {
    mount('1h', false)
    await vi.advanceTimersByTimeAsync(30_000)
    expect(stats).not.toHaveBeenCalled()
  })

  it('stops when the component goes away', async () => {
    mount('1h')
    await vi.advanceTimersByTimeAsync(0)
    app!.unmount()
    app = null
    await vi.advanceTimersByTimeAsync(60_000)
    expect(stats).toHaveBeenCalledTimes(1)
  })
})

describe('useMetricRange', () => {
  function range(): ReturnType<typeof useMetricRange> {
    let r!: ReturnType<typeof useMetricRange>
    createApp(Host, {
      setup: () => {
        r = useMetricRange()
      },
    }).mount(document.createElement('div'))
    return r
  }
  it('defaults to one hour and remembers the choice in this browser', async () => {
    const r = range()
    expect(r.value).toBe('1h')
    r.value = '24h'
    await nextTick()
    expect(localStorage.getItem('ops.metricRange')).toBe('24h')
    expect(range().value).toBe('24h')
  })
  it('ignores a stored value that is not a range', () => {
    localStorage.setItem('ops.metricRange', '3d')
    expect(range().value).toBe('1h')
  })
})
