import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import { ApiError, buildUrl } from '@/api/http'
import type { HostSeriesResult, HostSnapshot, HostTop } from '@/api/types'
import { EventStream, type EventSourceFactory } from '@/sse/eventStream'
import { HOST_RANGES, HOST_TICKS, appendSample, type HostRange } from '@/utils/host'

const RANGE_KEY = 'ops.hostRange'

/** What a watcher needs: the overview's row, or the whole page. */
export type HostScope = 'overview' | 'page'

/** The overview's categories: enough for its cards and their curves. */
const OVERVIEW_METRICS = ['cpu', 'mem', 'gpu', 'disk', 'power']

export type TopBy = 'cpu' | 'mem' | 'gpu_mem'

function savedRange(): HostRange {
  try {
    const v = localStorage.getItem(RANGE_KEY) as HostRange | null
    if (v && HOST_RANGES.includes(v)) return v
  } catch {
    // storage unavailable
  }
  return '1h'
}

/**
 * The host's resources (SPEC-0008 3.5): the snapshot, the curves of the
 * chosen range, the rankings and the 7-day temperature and power history.
 * Pages call watch(scope) while they are shown; the first watcher loads
 * and opens a stream of host.sample (only those, a stream of its own), the
 * last one closes it. Live samples extend the 1-hour curves; the snapshot
 * and the rankings refresh every 30 s, longer ranges every minute. A
 * principal without host:read gets `forbidden` and nothing is opened.
 */
export const useHostStore = defineStore('host', () => {
  const snapshot = ref<HostSnapshot | null>(null)
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  const forbidden = ref(false)
  const series = ref<HostSeriesResult | null>(null)
  const seriesError = ref<unknown>(null)
  const range = ref<HostRange>(savedRange())
  const scope = ref<HostScope>('overview')
  const tops = ref<Record<TopBy, HostTop | null>>({ cpu: null, mem: null, gpu_mem: null })
  const history = ref<HostSeriesResult | null>(null)
  /** The latest host.sample values (key -> value) and their time. */
  const live = ref<{ time: number; values: Record<string, number> } | null>(null)

  let watchers = 0
  let stream: EventStream | null = null
  let timers: Array<ReturnType<typeof setInterval>> = []
  let factory: EventSourceFactory | undefined
  /** Tests provide a fake EventSource. */
  function setFactory(f: EventSourceFactory | undefined): void {
    factory = f
  }

  const intervalSec = () => {
    const m = /^(\d+)s$/.exec(snapshot.value?.interval ?? '')
    return m ? Number(m[1]) : 5
  }

  async function loadSnapshot(): Promise<void> {
    loading.value = true
    try {
      snapshot.value = await api.host()
      error.value = null
      forbidden.value = false
      loaded.value = true
    } catch (e) {
      error.value = e
      forbidden.value = e instanceof ApiError && e.status === 403
    } finally {
      loading.value = false
    }
  }

  async function loadSeries(): Promise<void> {
    const metrics = scope.value === 'overview' ? OVERVIEW_METRICS : []
    const r = scope.value === 'overview' ? '1h' : range.value
    try {
      const res = await api.hostSeries(r, metrics)
      // A range switched while loading: the newer request wins.
      if ((scope.value === 'overview' ? '1h' : range.value) === r) series.value = res
      seriesError.value = null
    } catch (e) {
      seriesError.value = e
    }
  }

  async function loadTops(): Promise<void> {
    const out = { ...tops.value }
    await Promise.all(
      (['cpu', 'mem', 'gpu_mem'] as const).map(async (by) => {
        try {
          out[by] = await api.hostTop(by, 5)
        } catch {
          out[by] = null
        }
      }),
    )
    tops.value = out
  }

  async function loadHistory(): Promise<void> {
    try {
      history.value = await api.hostSeries('7d', ['temp', 'power'])
    } catch {
      history.value = null
    }
  }

  function onSample(data: Record<string, unknown> | undefined): void {
    if (!data) return
    const t = typeof data.time === 'string' ? Date.parse(data.time) / 1000 : NaN
    const values = (data.values ?? {}) as Record<string, number>
    if (!Number.isFinite(t)) return
    live.value = { time: Math.floor(t), values }
    const r = series.value
    const shown = scope.value === 'overview' ? '1h' : range.value
    if (r && shown === '1h')
      series.value = appendSample(r, Math.floor(t), values, intervalSec(), HOST_TICKS['1h'].window)
  }

  function openStream(): void {
    if (stream) return
    stream = new EventStream({
      url: buildUrl('/events/stream', { type: 'host.sample' }),
      types: ['host.sample'],
      ...(factory ? { factory } : {}),
      onEvent: (ev) => {
        if (ev.type === 'host.sample') onSample(ev.data as Record<string, unknown> | undefined)
      },
      onStatus: () => {},
      onReset: () => void loadSeries(),
      onOpen: (reconnected) => {
        if (reconnected) void loadSeries()
      },
    })
    stream.start()
  }

  function startTimers(): void {
    stopTimers()
    const visible = () => typeof document === 'undefined' || !document.hidden
    timers.push(
      setInterval(() => {
        if (!visible()) return
        void loadSnapshot()
        if (scope.value === 'page') void loadTops()
      }, 30_000),
    )
    timers.push(
      setInterval(() => {
        const shown = scope.value === 'overview' ? '1h' : range.value
        if (visible() && shown !== '1h') void loadSeries()
      }, 60_000),
    )
  }

  function stopTimers(): void {
    timers.forEach((t) => clearInterval(t))
    timers = []
  }

  async function begin(): Promise<void> {
    await loadSnapshot()
    if (forbidden.value || !snapshot.value) return
    await Promise.all([
      loadSeries(),
      scope.value === 'page' ? loadTops() : null,
      scope.value === 'page' ? loadHistory() : null,
    ])
    if (watchers === 0) return
    if (snapshot.value.supported) openStream()
    startTimers()
  }

  /** Starts watching for a page; returns the function that stops it. */
  function watch(s: HostScope): () => void {
    watchers++
    const changed = scope.value !== s
    scope.value = s
    if (watchers === 1 || changed) {
      if (changed) series.value = null
      void begin()
    }
    let done = false
    return () => {
      if (done) return
      done = true
      watchers--
      if (watchers > 0) return
      stream?.stop()
      stream = null
      stopTimers()
    }
  }

  function setRange(r: HostRange): void {
    if (r === range.value) return
    range.value = r
    try {
      localStorage.setItem(RANGE_KEY, r)
    } catch {
      // The choice still applies for this page view.
    }
    series.value = null
    void loadSeries()
  }

  return {
    snapshot,
    loaded,
    loading,
    error,
    forbidden,
    series,
    seriesError,
    range,
    scope,
    tops,
    history,
    live,
    watch,
    setRange,
    loadSnapshot,
    loadSeries,
    loadTops,
    setFactory,
  }
})
