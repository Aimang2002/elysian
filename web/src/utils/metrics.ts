// Turns the API's stats samples into the series the charts draw.
import type { StatsSample } from '@/api/types'

export interface MetricSeries {
  /** Seconds since the epoch. */
  times: number[]
  values: Array<number | null>
}

/** "10s" -> 10, "1m" -> 60, "1m30s" -> 90; 10 for anything else. */
export function intervalSeconds(interval: string): number {
  const m = /^(?:(\d+)h)?(?:(\d+)m(?!s))?(?:(\d+(?:\.\d+)?)s)?$/.exec(interval)
  if (!m || (!m[1] && !m[2] && !m[3])) return 10
  return Number(m[1] ?? 0) * 3600 + Number(m[2] ?? 0) * 60 + Number(m[3] ?? 0)
}

/**
 * One series from the samples: the value of each sample, and a null (no
 * sample) wherever more than one and a half intervals passed, so the chart
 * breaks the line there instead of drawing across a stop or a restart.
 */
export function toSeries(
  samples: ReadonlyArray<StatsSample>,
  interval: number,
  pick: (s: StatsSample) => number,
  minutesUntil: number | null = null,
): MetricSeries {
  const times: number[] = []
  const values: Array<number | null> = []
  let prev: number | null = null
  for (const s of samples) {
    const t = Math.floor(Date.parse(s.time) / 1000)
    if (Number.isNaN(t)) continue
    // After a stored minute (a restart's backfill) the next point is up to a minute away.
    const step =
      minutesUntil !== null && prev !== null && prev <= minutesUntil ? Math.max(interval, 60) : interval
    if (prev !== null && t - prev > step * 1.5) {
      times.push(prev + step)
      values.push(null)
    }
    times.push(t)
    values.push(pick(s))
    prev = t
  }
  return { times, values }
}

export const cpuOf = (s: StatsSample): number => s.cpu_percent
export const memoryMB = (s: StatsSample): number => s.rss_bytes / 1048576

/** The newest value, or null when there is none or it is older than a few intervals (the unit is not sampled any more). */
export function latest(series: MetricSeries, interval: number, now = Date.now()): number | null {
  for (let i = series.values.length - 1; i >= 0; i--) {
    const v = series.values[i]
    if (v === null || v === undefined) continue
    return now / 1000 - series.times[i]! > interval * 3 + 60 ? null : v
  }
  return null
}
