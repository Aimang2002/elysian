// Pure helpers of the resources page and the overview's resource row
// (SPEC-0008 3.5, SPEC-0009): ranges, refresh rates, number formats by
// unit, series lookup, live appends, the current values of a sample and
// the memory stack.
import type { HostSeriesResult, HostSnapshot } from '@/api/types'

/**
 * The ranges of the resources page: `live` is the last 2 minutes at the
 * chosen refresh rate, kept in the browser only (SPEC-0009); the others
 * come from GET /host/series.
 */
export type HostRange = 'live' | '1h' | '6h' | '24h' | '7d' | '30d'
export const HOST_RANGES: readonly HostRange[] = ['live', '1h', '6h', '24h', '7d', '30d']
/** The ranges served from aggregates (SPEC-0019): cached per range, refreshed as buckets close. */
export const LONG_RANGES: readonly HostRange[] = ['7d', '30d']

/** Seconds between two time labels and the window shown, by range. */
export const HOST_TICKS: Record<HostRange, { step: number; window: number }> = {
  live: { step: 30, window: 120 },
  '1h': { step: 900, window: 3600 },
  '6h': { step: 3600, window: 21600 },
  '24h': { step: 21600, window: 86400 },
  '7d': { step: 86400, window: 604800 },
  '30d': { step: 432000, window: 2592000 },
}

/** The refresh rates (ms) of the resources page and the overview (SPEC-0009 3.1). */
/** The owner types the rate in seconds: 0.1 s to 60 s, in steps of 0.1 s (SPEC-0009, revised). */
export const MIN_RATE = 100
export const MAX_RATE = 60000
/** A refresh rate in milliseconds, a multiple of 100 between MIN_RATE and MAX_RATE. */
export type RefreshRate = number
/** The default: the recording interval. */
export const DEFAULT_RATE: RefreshRate = 5000

export function isRefreshRate(v: number): v is RefreshRate {
  return Number.isInteger(v) && v >= MIN_RATE && v <= MAX_RATE && v % 100 === 0
}

/** Seconds as typed (0.1-60) to a rate: rounded to 0.1 s and kept within the limits; null when not a number. */
export function rateFromSeconds(s: number | null | undefined): RefreshRate | null {
  if (s === null || s === undefined || !Number.isFinite(s)) return null
  const ms = Math.round(s * 10) * 100
  return Math.min(MAX_RATE, Math.max(MIN_RATE, ms))
}

/** A rate as the event stream's host_interval: 100ms, 2s, 1m. */
export function rateParam(ms: number): string {
  if (ms < 1000) return `${ms}ms`
  return `${ms / 1000}s`
}

/** A rate as people read it, always in seconds: 0.1 秒, 5 秒, 60 秒. */
export function rateText(t: (key: string, named: Record<string, unknown>) => string, ms: number): string {
  return t('resources.rate.s', { n: Number((ms / 1000).toFixed(1)) })
}

/** A sampling interval of the API ("5s", "1m0s", "250ms") in ms; null when unreadable. */
export function intervalMs(s: string | undefined): number | null {
  const m = /^(?:(\d+)m)?(?:(\d+(?:\.\d+)?)s)?(?:(\d+)ms)?$/.exec(s ?? '')
  if (!m || !s) return null
  return Number(m[1] ?? 0) * 60000 + Number(m[2] ?? 0) * 1000 + Number(m[3] ?? 0)
}

/** The unit of a series as the API names it. */
export type HostUnit = 'percent' | 'bytes' | 'bytes_per_second' | 'celsius' | 'watts' | 'load' | 'bool'

const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB']

/** 1.5 GiB, 512 MiB, 0 B. */
export function formatBytes(v: number): string {
  let x = Math.abs(v)
  let i = 0
  while (x >= 1024 && i < BYTE_UNITS.length - 1) {
    x /= 1024
    i++
  }
  const n = x >= 100 || i === 0 ? Math.round(x).toString() : x.toFixed(1)
  return `${v < 0 ? '-' : ''}${n} ${BYTE_UNITS[i]}`
}

/** 12.5, 3, 412: one decimal below 100 when there is a fraction. */
export function num(v: number): string {
  const r = Math.round(v * 10) / 10
  return Math.abs(r) >= 100 || Number.isInteger(r) ? String(Math.round(v)) : r.toFixed(1)
}

/** A value with its unit, for tooltips and readouts. */
export function formatValue(v: number, unit: HostUnit | string): string {
  switch (unit) {
    case 'percent':
      return `${num(v)}%`
    case 'bytes':
      return formatBytes(v)
    case 'bytes_per_second':
      return `${formatBytes(v)}/s`
    case 'celsius':
      return `${Math.round(v)} °C`
    case 'watts':
      return `${num(v)} W`
    case 'load':
      return v.toFixed(2)
    default:
      return num(v)
  }
}

/** A short axis label: 8G, 512M, 40%, 1.2M/s. */
export function axisValue(v: number, unit: HostUnit | string): string {
  if (unit === 'bytes' || unit === 'bytes_per_second') {
    if (v === 0) return '0'
    const short = formatBytes(v).replace(/iB$/, '').replace(' ', '')
    return unit === 'bytes' ? short : `${short}/s`
  }
  if (unit === 'percent') return `${num(v)}%`
  return num(v)
}

/** The values of one series key aligned with result.times (all null when absent). */
export function valuesOf(r: HostSeriesResult | null, key: string): Array<number | null> {
  if (!r) return []
  const s = r.series.find((x) => x.key === key)
  return s ? s.values : r.times.map(() => null)
}

/** The maxima of one series key (minute aggregates); the values when absent. */
export function maxOf(r: HostSeriesResult | null, key: string): Array<number | null> {
  if (!r) return []
  const s = r.series.find((x) => x.key === key)
  return s?.max ?? valuesOf(r, key)
}

/** The labels of a metric present in the result ("net.rx" -> interfaces), in order. */
export function labelsOf(r: HostSeriesResult | null, metric: string): string[] {
  if (!r) return []
  return r.series.filter((s) => s.metric === metric && s.label).map((s) => s.label!)
}

/** The last non-null value of a series key. */
export function lastOf(r: HostSeriesResult | null, key: string): number | null {
  const v = valuesOf(r, key)
  for (let i = v.length - 1; i >= 0; i--) if (v[i] !== null && v[i] !== undefined) return v[i]!
  return null
}

/**
 * Appends one live sample (host.sample) to a 1-hour result in place of a
 * new fetch: one more time for every series, null where the sample has no
 * value; points older than the window fall off the front. A sample further
 * from the last point than two intervals is preceded by a null point, so
 * the line breaks there. Keys the result does not have yet wait for the
 * next reload.
 */
export function appendSample(
  r: HostSeriesResult,
  time: number,
  values: Record<string, number>,
  intervalSec: number,
  windowSec: number,
): HostSeriesResult {
  const last = r.times.length ? r.times[r.times.length - 1]! : null
  if (last !== null && time <= last) return r
  const times = [...r.times]
  const gap = last !== null && time - last > intervalSec * 2
  if (gap) times.push(last + intervalSec)
  times.push(time)
  const cut = times.findIndex((t) => t >= time - windowSec)
  const drop = cut < 0 ? 0 : cut
  const series = r.series.map((s) => {
    const vals = [...s.values]
    if (gap) vals.push(null)
    vals.push(values[s.key] ?? null)
    const out = { ...s, values: vals.slice(drop) }
    if (s.max) {
      const m = [...s.max]
      if (gap) m.push(null)
      m.push(values[s.key] ?? null)
      out.max = m.slice(drop)
    }
    return out
  })
  return { ...r, times: times.slice(drop), series, to: new Date(time * 1000).toISOString() }
}

/** The points of a result within the last windowSec (the live view's start). */
export function tail(r: HostSeriesResult, windowSec: number): HostSeriesResult {
  const last = r.times.length ? r.times[r.times.length - 1]! : 0
  const from = r.times.findIndex((t) => t >= last - windowSec)
  const drop = from < 0 ? r.times.length : from
  if (drop === 0) return r
  return {
    ...r,
    times: r.times.slice(drop),
    series: r.series.map((s) => ({
      ...s,
      values: s.values.slice(drop),
      ...(s.max ? { max: s.max.slice(drop) } : {}),
    })),
  }
}

/**
 * The snapshot with the values of a host.sample laid over it (SPEC-0009):
 * CPU (total, parts, cores, load), memory and swap, disk and network
 * throughput, temperatures and the GPUs' readings. Values the sample does
 * not have (rates on the first sample) keep the snapshot's.
 */
export function overlaySnapshot(
  snap: HostSnapshot,
  time: number,
  values: Record<string, number>,
): HostSnapshot {
  const v = (k: string): number | undefined => (typeof values[k] === 'number' ? values[k] : undefined)
  const out: HostSnapshot = { ...snap, time: new Date(time * 1000).toISOString() }
  if (snap.cpu) {
    const c = { ...snap.cpu }
    const set = (
      field: 'total_percent' | 'user_percent' | 'system_percent' | 'iowait_percent' | 'steal_percent',
      k: string,
    ) => {
      const x = v(k)
      if (x !== undefined) c[field] = x
    }
    set('total_percent', 'cpu.total')
    set('user_percent', 'cpu.user')
    set('system_percent', 'cpu.system')
    set('iowait_percent', 'cpu.iowait')
    set('steal_percent', 'cpu.steal')
    const cores = Array.from({ length: c.cores }, (_, i) => v(`cpu.core{${i}}`))
    if (c.cores > 0 && cores.every((x) => x !== undefined)) c.per_core_percent = cores as number[]
    const l1 = v('load.1')
    const l5 = v('load.5')
    const l15 = v('load.15')
    if (l1 !== undefined && l5 !== undefined && l15 !== undefined)
      c.load = { one: l1, five: l5, fifteen: l15 }
    out.cpu = c
  }
  if (snap.memory && v('mem.total') !== undefined) {
    const m = { ...snap.memory }
    m.total_bytes = v('mem.total')!
    m.used_bytes = v('mem.used') ?? m.used_bytes
    m.cached_bytes = v('mem.cached') ?? m.cached_bytes
    m.available_bytes = v('mem.available') ?? m.available_bytes
    m.swap_total_bytes = v('swap.total') ?? m.swap_total_bytes
    m.swap_used_bytes = v('swap.used') ?? m.swap_used_bytes
    const p = v('mem.pressure')
    if (p !== undefined) m.pressure_some_avg60 = p
    out.memory = m
  }
  out.network = snap.network.map((n) => ({
    ...n,
    ...(v(`net.rx{${n.interface}}`) !== undefined
      ? { rx_bytes_per_second: v(`net.rx{${n.interface}}`) }
      : {}),
    ...(v(`net.tx{${n.interface}}`) !== undefined
      ? { tx_bytes_per_second: v(`net.tx{${n.interface}}`) }
      : {}),
  }))
  out.disk_io = snap.disk_io.map((d) => ({
    ...d,
    ...(v(`diskio.read{${d.device}}`) !== undefined
      ? { read_bytes_per_second: v(`diskio.read{${d.device}}`) }
      : {}),
    ...(v(`diskio.write{${d.device}}`) !== undefined
      ? { write_bytes_per_second: v(`diskio.write{${d.device}}`) }
      : {}),
    ...(v(`diskio.busy{${d.device}}`) !== undefined ? { busy_percent: v(`diskio.busy{${d.device}}`) } : {}),
  }))
  out.temperatures = snap.temperatures.map((x) => ({ ...x, celsius: v(`temp{${x.sensor}}`) ?? x.celsius }))
  out.gpus = snap.gpus.map((g) => {
    if (g.state !== 'ok') return g
    const k = (m: string) => v(`${m}{${g.id}}`)
    return {
      ...g,
      ...(k('gpu.util') !== undefined ? { utilization_percent: k('gpu.util') } : {}),
      ...(k('gpu.mem_used') !== undefined ? { memory_used_bytes: k('gpu.mem_used') } : {}),
      ...(k('gpu.mem_total') !== undefined ? { memory_total_bytes: k('gpu.mem_total') } : {}),
      ...(k('gpu.temp') !== undefined ? { temperature_celsius: k('gpu.temp') } : {}),
      ...(k('gpu.power') !== undefined ? { power_watts: k('gpu.power') } : {}),
    }
  })
  return out
}

/**
 * The memory stack, bottom to top: used, the cache that is available, the
 * rest of available. The three add up to the total (available counts
 * reclaimable cache, so drawing used + cached + available would overshoot).
 */
export function memoryStack(
  used: ReadonlyArray<number | null>,
  cached: ReadonlyArray<number | null>,
  available: ReadonlyArray<number | null>,
): { used: Array<number | null>; cache: Array<number | null>; free: Array<number | null> } {
  const out = {
    used: [] as Array<number | null>,
    cache: [] as Array<number | null>,
    free: [] as Array<number | null>,
  }
  used.forEach((u, i) => {
    const c = cached[i] ?? null
    const a = available[i] ?? null
    if (u === null || c === null || a === null) {
      out.used.push(null)
      out.cache.push(null)
      out.free.push(null)
      return
    }
    const cache = Math.min(c, a)
    out.used.push(u)
    out.cache.push(cache)
    out.free.push(a - cache)
  })
  return out
}

/** Running sums for a stacked chart; a null anywhere in a column leaves the column null. */
export function stack(layers: ReadonlyArray<ReadonlyArray<number | null>>): Array<Array<number | null>> {
  const n = layers[0]?.length ?? 0
  const out = layers.map(() => [] as Array<number | null>)
  for (let i = 0; i < n; i++) {
    let sum = 0
    let broken = false
    layers.forEach((l, k) => {
      const v = l[i]
      if (v === null || v === undefined) broken = true
      else sum += v
      out[k]!.push(broken ? null : sum)
    })
  }
  return out
}

/** Down-samples values to n buckets (mean; null for an empty bucket), for the mini curves. */
export function buckets(values: ReadonlyArray<number | null>, n: number): Array<number | null> {
  if (values.length <= n) return [...values]
  const out: Array<number | null> = []
  const size = values.length / n
  for (let b = 0; b < n; b++) {
    let sum = 0
    let k = 0
    for (let i = Math.floor(b * size); i < Math.floor((b + 1) * size); i++) {
      const v = values[i]
      if (v !== null && v !== undefined) {
        sum += v
        k++
      }
    }
    out.push(k ? sum / k : null)
  }
  return out
}

/** The highest value of a series within the last `seconds`. */
export function maxSince(
  times: ReadonlyArray<number>,
  values: ReadonlyArray<number | null>,
  seconds: number,
): number | null {
  if (!times.length) return null
  const from = times[times.length - 1]! - seconds
  let m: number | null = null
  times.forEach((t, i) => {
    const v = values[i]
    if (t >= from && v !== null && v !== undefined) m = m === null ? v : Math.max(m, v)
  })
  return m
}

/** The start of the last stretch on battery (power.ac below 1) within the data, in seconds. */
export function lastOutage(times: ReadonlyArray<number>, ac: ReadonlyArray<number | null>): number | null {
  let start: number | null = null
  for (let i = times.length - 1; i >= 0; i--) {
    const v = ac[i]
    if (v === null || v === undefined) continue
    if (v < 1) start = times[i]!
    else if (start !== null) break
  }
  return start
}
