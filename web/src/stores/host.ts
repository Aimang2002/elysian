import { defineStore } from 'pinia'
import { computed, ref, shallowRef, watch as watchRef } from 'vue'

import { api } from '@/api/client'
import { ApiError, buildUrl } from '@/api/http'
import type { HostSeriesResult, HostSnapshot, HostTop } from '@/api/types'
import { EventStream, type EventSourceFactory } from '@/sse/eventStream'
import {
  DEFAULT_RATE,
  HOST_RANGES,
  HOST_TICKS,
  LONG_RANGES,
  appendSample,
  intervalMs,
  isRefreshRate,
  overlaySnapshot,
  rateParam,
  tail,
  type HostRange,
  type RefreshRate,
} from '@/utils/host'

const RANGE_KEY = 'ops.hostRange'
const RATE_KEY = 'ops.hostRate'

/** Charts and readouts change at most this often (10 times a second, the fastest rate). */
const FLUSH_MS = 100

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

function savedRate(): RefreshRate {
  try {
    const v = Number(localStorage.getItem(RATE_KEY))
    if (isRefreshRate(v)) return v
  } catch {
    // storage unavailable
  }
  return DEFAULT_RATE
}

const pageHidden = () => typeof document !== 'undefined' && document.hidden

/** One host.sample as the store keeps it. */
export interface HostSample {
  /** Seconds since the epoch, with the milliseconds. */
  time: number
  values: Record<string, number>
  /** From the live sampler (SPEC-0009), not a recorded sample. */
  live: boolean
}

/**
 * The host's resources (SPEC-0008 3.5, SPEC-0009): the snapshot, the
 * curves of the chosen range, the rankings and the 7-day temperature and
 * power history (taken from the 7-day curves). Pages call watch(scope) while they are shown; the first
 * watcher loads and opens a stream of host.sample (only those, a stream of
 * its own) at the chosen refresh rate, the last one closes it. Samples
 * update the current values (`current`), extend the 1-hour curves at the
 * recording interval and draw the live range (the last 2 minutes, in this
 * browser only); readouts and charts change at most 10 times a second.
 * While the page is hidden the rate drops to the recording interval and
 * comes back when it is shown. The snapshot and the rankings refresh every
 * 30 s, 6 and 24 hours every minute, 7 and 30 days as a bucket closes (10
 * minutes, an hour). The ranges keep their last curves: switching back
 * shows them at once while they load again (for 7 and 30 days the browser
 * checks its copy, SPEC-0019 3.7), and the page loads the 7 days with its
 * first curves. A principal without host:read gets
 * `forbidden` and nothing is opened.
 */
export const useHostStore = defineStore('host', () => {
  const snapshot = ref<HostSnapshot | null>(null)
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  const forbidden = ref(false)
  const series = shallowRef<HostSeriesResult | null>(null)
  const seriesError = ref<unknown>(null)
  const range = ref<HostRange>(savedRange())
  const scope = ref<HostScope>('overview')
  const tops = ref<Record<TopBy, HostTop | null>>({ cpu: null, mem: null, gpu_mem: null })
  /** The page's last curves of each range (all categories). */
  const byRange = shallowRef<Partial<Record<HostRange, HostSeriesResult>>>({})
  /** The 7-day temperature and power history: the 7-day curves. */
  const history = computed<HostSeriesResult | null>(() => byRange.value['7d'] ?? null)
  /** The latest host.sample. */
  const live = shallowRef<HostSample | null>(null)
  /** The chosen refresh rate in ms (this browser's choice). */
  const rate = ref<RefreshRate>(savedRate())
  const hidden = ref(pageHidden())
  /** About how many bytes one sample takes on the wire (for the bandwidth hint). */
  const sampleBytes = ref<number | null>(null)

  /** The recording interval in ms (5 s). */
  const recordedMs = computed(() => intervalMs(snapshot.value?.interval) ?? DEFAULT_RATE)
  /** The rate in effect: the chosen one, at most the recording interval while the page is hidden. */
  const effectiveRate = computed(() => (hidden.value ? Math.max(rate.value, recordedMs.value) : rate.value))
  /** Bytes per second at the chosen rate; null until a sample was seen. */
  const bandwidth = computed(() =>
    sampleBytes.value === null ? null : (sampleBytes.value * 1000) / rate.value,
  )
  /** The snapshot with the latest sample's values (what readouts show). */
  const current = computed<HostSnapshot | null>(() => {
    const s = snapshot.value
    const l = live.value
    if (!s || !s.supported || !l) return s
    if (s.time && Date.parse(s.time) / 1000 > l.time) return s
    return overlaySnapshot(s, l.time, l.values)
  })

  let watchers = 0
  let stream: EventStream | null = null
  let timers: Array<ReturnType<typeof setInterval>> = []
  let factory: EventSourceFactory | undefined
  let pending: HostSample[] = []
  let lastFlush = 0
  let flushTimer: ReturnType<typeof setTimeout> | null = null
  /** Tests provide a fake EventSource. */
  function setFactory(f: EventSourceFactory | undefined): void {
    factory = f
  }

  /** The range the charts show: the overview always shows the last hour. */
  const shown = (): HostRange => (scope.value === 'overview' ? '1h' : range.value)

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

  function remember(r: HostRange, res: HostSeriesResult): void {
    if (r !== 'live' && r !== '1h') byRange.value = { ...byRange.value, [r]: res }
  }

  async function loadSeries(): Promise<void> {
    const metrics = scope.value === 'overview' ? OVERVIEW_METRICS : []
    const r = shown()
    try {
      // The live range starts with the recorded samples of its window.
      const res = await api.hostSeries(r === 'live' ? '1h' : r, metrics)
      if (scope.value === 'page') remember(r, res)
      // A range switched while loading: the newer request wins.
      if (shown() === r) series.value = r === 'live' ? tail(res, HOST_TICKS.live.window) : res
      seriesError.value = null
    } catch (e) {
      seriesError.value = e
    }
  }

  /** Loads a range the page does not show (the 7 days in the background). */
  async function loadQuiet(r: HostRange): Promise<void> {
    try {
      const res = await api.hostSeries(r, [])
      remember(r, res)
      if (shown() === r) series.value = res
    } catch {
      // The range loads again when it is chosen.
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

  /** Applies the samples received since the last flush. */
  function flush(): void {
    if (flushTimer !== null) {
      clearTimeout(flushTimer)
      flushTimer = null
    }
    lastFlush = Date.now()
    const batch = pending
    pending = []
    if (!batch.length) return
    let r = series.value
    const view = shown()
    const recSec = recordedMs.value / 1000
    const rateSec = effectiveRate.value / 1000
    for (const p of batch) {
      if (!r) break
      if (view === 'live') {
        // A break only where samples are missing for two recording intervals.
        r = appendSample(r, p.time, p.values, Math.max(rateSec, recSec), HOST_TICKS.live.window)
      } else if (view === '1h') {
        // The hour keeps the recording interval: faster samples are skipped.
        const last = r.times.length ? r.times[r.times.length - 1]! : null
        const t = Math.floor(p.time)
        if (last === null || t - last >= recSec * 0.9)
          r = appendSample(r, t, p.values, Math.max(recSec, rateSec), HOST_TICKS['1h'].window)
      }
    }
    if (r !== series.value) series.value = r
    live.value = batch[batch.length - 1]!
  }

  function onSample(data: Record<string, unknown> | undefined): void {
    if (!data) return
    const t = typeof data.time === 'string' ? Date.parse(data.time) / 1000 : NaN
    if (!Number.isFinite(t)) return
    const values = (data.values ?? {}) as Record<string, number>
    // The envelope and the SSE framing add about 100 bytes to the data.
    const size = JSON.stringify(data).length + 100
    sampleBytes.value = sampleBytes.value === null ? size : sampleBytes.value * 0.8 + size * 0.2
    pending.push({ time: t, values, live: data.live === true })
    const wait = FLUSH_MS - (Date.now() - lastFlush)
    if (wait <= 0) flush()
    else if (flushTimer === null) flushTimer = setTimeout(flush, wait)
  }

  function streamUrl(): string {
    const ms = effectiveRate.value
    return buildUrl('/events/stream', {
      type: 'host.sample',
      ...(ms !== recordedMs.value ? { host_interval: rateParam(ms) } : {}),
    })
  }

  function openStream(): void {
    if (stream) return
    stream = new EventStream({
      url: streamUrl(),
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

  function closeStream(): void {
    stream?.stop()
    stream = null
    pending = []
    if (flushTimer !== null) {
      clearTimeout(flushTimer)
      flushTimer = null
    }
  }

  // A new rate (chosen, or the page hidden or shown again) takes effect at once.
  watchRef(effectiveRate, () => {
    if (!stream) return
    closeStream()
    openStream()
  })

  function onVisibility(): void {
    hidden.value = pageHidden()
  }

  function startTimers(): void {
    stopTimers()
    const visible = () => !pageHidden()
    timers.push(
      setInterval(() => {
        if (!visible()) return
        void loadSnapshot()
        if (scope.value === 'page') void loadTops()
      }, 30_000),
    )
    timers.push(
      setInterval(() => {
        const r = shown()
        if (visible() && (r === '6h' || r === '24h')) void loadSeries()
      }, 60_000),
    )
    // The long ranges change when a bucket closes; in between the browser's
    // check costs a 304. The 7 days also keep the temperature history fresh.
    timers.push(
      setInterval(() => {
        if (!visible() || scope.value !== 'page') return
        if (shown() === '7d') void loadSeries()
        else void loadQuiet('7d')
      }, 600_000),
    )
    timers.push(
      setInterval(() => {
        if (visible() && shown() === '30d') void loadSeries()
      }, 3_600_000),
    )
  }

  function stopTimers(): void {
    timers.forEach((t) => clearInterval(t))
    timers = []
  }

  async function begin(): Promise<void> {
    await loadSnapshot()
    if (forbidden.value || !snapshot.value) return
    // The page also loads the 7 days at once: the temperature history needs
    // them, and choosing "7 天" then shows them without waiting.
    const page = scope.value === 'page'
    await Promise.all([
      loadSeries(),
      page ? loadTops() : null,
      page && shown() !== '7d' ? loadQuiet('7d') : null,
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
    if (watchers === 1 && typeof document !== 'undefined') {
      hidden.value = pageHidden()
      document.addEventListener('visibilitychange', onVisibility)
    }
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
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibility)
      closeStream()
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
    // What this range showed last, at once; then the fresh curves.
    series.value = LONG_RANGES.includes(r) || r === '6h' || r === '24h' ? (byRange.value[r] ?? null) : null
    void loadSeries()
  }

  /** Chooses the refresh rate (kept in this browser). */
  function setRate(ms: number): void {
    if (!isRefreshRate(ms) || ms === rate.value) return
    rate.value = ms
    try {
      localStorage.setItem(RATE_KEY, String(ms))
    } catch {
      // The choice still applies for this page view.
    }
  }

  return {
    snapshot,
    current,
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
    rate,
    hidden,
    effectiveRate,
    bandwidth,
    watch,
    setRange,
    setRate,
    loadSnapshot,
    loadSeries,
    loadTops,
    setFactory,
  }
})
