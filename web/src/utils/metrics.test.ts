import { describe, expect, it } from 'vitest'

import type { StatsSample } from '@/api/types'

import { cpuOf, intervalSeconds, latest, memoryMB, toSeries } from './metrics'

const sample = (iso: string, cpu: number, rss = 0): StatsSample => ({
  time: iso,
  cpu_seconds: 0,
  cpu_percent: cpu,
  rss_bytes: rss,
  processes: 1,
})

describe('intervalSeconds', () => {
  it('reads the API spellings', () => {
    expect(['10s', '1s', '1m', '1m0s', '1m30s', '2h', 'weird', ''].map(intervalSeconds)).toEqual([
      10, 1, 60, 60, 90, 7200, 10, 10,
    ])
  })
})

describe('toSeries', () => {
  it('treats stored minutes before minutesUntil as a minute apart, not as gaps (SPEC-0019)', () => {
    const until = Math.floor(Date.parse('2026-11-26T12:02:00Z') / 1000)
    const s = toSeries(
      [
        sample('2026-11-26T12:00:00Z', 1),
        sample('2026-11-26T12:01:00Z', 2),
        sample('2026-11-26T12:02:00Z', 3),
        sample('2026-11-26T12:02:40Z', 4),
        sample('2026-11-26T12:02:50Z', 5),
      ],
      10,
      cpuOf,
      until,
    )
    expect(s.values).toEqual([1, 2, 3, 4, 5])
    // Without it the same minutes are gaps at a 10-second interval.
    expect(
      toSeries([sample('2026-11-26T12:00:00Z', 1), sample('2026-11-26T12:01:00Z', 2)], 10, cpuOf).values,
    ).toEqual([1, null, 2])
  })
  it('maps samples to seconds and values, in order', () => {
    const s = toSeries([sample('2026-11-26T12:00:00Z', 1.5), sample('2026-11-26T12:00:10Z', 2.5)], 10, cpuOf)
    expect(s.times).toEqual([Date.UTC(2026, 10, 26, 12) / 1000, Date.UTC(2026, 10, 26, 12) / 1000 + 10])
    expect(s.values).toEqual([1.5, 2.5])
  })

  it('breaks the line where samples are missing instead of connecting across them', () => {
    // A minute series with one empty minute (12:01) and a long stop afterwards.
    const s = toSeries(
      [
        sample('2026-11-26T12:00:00Z', 1),
        sample('2026-11-26T12:02:00Z', 2),
        sample('2026-11-26T12:03:00Z', 3),
        sample('2026-11-26T13:00:00Z', 4),
      ],
      60,
      cpuOf,
    )
    expect(s.values).toEqual([1, null, 2, 3, null, 4])
    expect(s.times).toHaveLength(6)
    // Times stay strictly increasing (uPlot needs that).
    for (let i = 1; i < s.times.length; i++) expect(s.times[i]!).toBeGreaterThan(s.times[i - 1]!)
  })

  it('does not break the line for ordinary jitter', () => {
    const s = toSeries([sample('2026-11-26T12:00:00Z', 1), sample('2026-11-26T12:00:14Z', 2)], 10, cpuOf)
    expect(s.values).toEqual([1, 2])
  })

  it('converts memory to MB and skips samples without a valid time', () => {
    const s = toSeries([sample('nope', 1), sample('2026-11-26T12:00:00Z', 0, 5 * 1048576)], 10, memoryMB)
    expect(s.values).toEqual([5])
  })

  it('handles no samples', () => {
    expect(toSeries([], 10, cpuOf)).toEqual({ times: [], values: [] })
  })
})

describe('latest', () => {
  const series = { times: [1000, 1010, 1020], values: [1, 2, null] as Array<number | null> }
  it('is the newest value that exists', () => {
    expect(latest(series, 10, 1025_000)).toBe(2)
  })
  it('is null when nothing was sampled for a while (the unit is not running)', () => {
    expect(latest(series, 10, (1010 + 3600) * 1000)).toBeNull()
  })
  it('is null without data', () => {
    expect(latest({ times: [], values: [] }, 10)).toBeNull()
  })
})
