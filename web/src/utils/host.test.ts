import { describe, expect, it } from 'vitest'

import type { HostSeriesResult } from '@/api/types'

import {
  appendSample,
  axisValue,
  buckets,
  formatBytes,
  formatValue,
  labelsOf,
  lastOutage,
  maxSince,
  memoryStack,
  stack,
  valuesOf,
} from './host'

function result(times: number[], values: Record<string, Array<number | null>>): HostSeriesResult {
  return {
    range: '1h',
    interval: '5s',
    from: '',
    to: '',
    times,
    series: Object.entries(values).map(([key, v]) => {
      const i = key.indexOf('{')
      return {
        key,
        metric: i < 0 ? key : key.slice(0, i),
        ...(i < 0 ? {} : { label: key.slice(i + 1, -1) }),
        unit: 'percent' as const,
        kind: 'gauge' as const,
        interval: '5s',
        values: v,
      }
    }),
  }
}

describe('host utils', () => {
  it('formats values by unit', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(1536)).toBe('1.5 KiB')
    expect(formatBytes(4 * 2 ** 30)).toBe('4.0 GiB')
    expect(formatValue(23.44, 'percent')).toBe('23.4%')
    expect(formatValue(2 ** 20, 'bytes_per_second')).toBe('1.0 MiB/s')
    expect(formatValue(52, 'celsius')).toBe('52 °C')
    expect(formatValue(0.99, 'load')).toBe('0.99')
    expect(axisValue(8 * 2 ** 30, 'bytes')).toBe('8.0G')
    expect(axisValue(0, 'bytes')).toBe('0')
  })

  it('finds series, labels and the last value; a missing key is all null', () => {
    const r = result([1, 2, 3], { 'net.rx{eth0}': [1, null, 3], 'net.rx{wlan0}': [4, 5, null] })
    expect(labelsOf(r, 'net.rx')).toEqual(['eth0', 'wlan0'])
    expect(valuesOf(r, 'cpu.total')).toEqual([null, null, null])
    expect(valuesOf(null, 'cpu.total')).toEqual([])
  })

  it('appends a live sample, marks a gap with a null point and drops what left the window', () => {
    const r = result([100, 105], { 'cpu.total': [1, 2], 'mem.used': [5, 6] })
    const a = appendSample(r, 110, { 'cpu.total': 3 }, 5, 3600)
    expect(a.times).toEqual([100, 105, 110])
    expect(valuesOf(a, 'cpu.total')).toEqual([1, 2, 3])
    expect(valuesOf(a, 'mem.used')).toEqual([5, 6, null])
    // The panel did not sample for a while: a null point breaks the line.
    const b = appendSample(a, 200, { 'cpu.total': 9 }, 5, 3600)
    expect(b.times).toEqual([100, 105, 110, 115, 200])
    expect(valuesOf(b, 'cpu.total')).toEqual([1, 2, 3, null, 9])
    // Older than the window: dropped. A sample not newer than the last: ignored.
    const c = appendSample(b, 3805, { 'cpu.total': 1 }, 5, 3600)
    expect(c.times).toEqual([205, 3805])
    expect(valuesOf(c, 'cpu.total')).toEqual([null, 1])
    expect(appendSample(c, 3805, { 'cpu.total': 7 }, 5, 3600)).toBe(c)
  })

  it('stacks memory to the total and keeps nulls as gaps', () => {
    const m = memoryStack([12, null], [3, 1], [4, 2])
    expect(m).toEqual({ used: [12, null], cache: [3, null], free: [1, null] })
    // More cache than available: the cache drawn is what is available.
    expect(memoryStack([10], [8], [6])).toEqual({ used: [10], cache: [6], free: [0] })
    expect(
      stack([
        [1, 2, null],
        [3, null, 1],
      ]),
    ).toEqual([
      [1, 2, null],
      [4, null, null],
    ])
  })

  it('down-samples, takes a recent maximum and finds the last outage', () => {
    expect(buckets([1, 3, null, null, 5, 7], 3)).toEqual([2, null, 6])
    expect(maxSince([0, 100, 200], [50, null, 10], 150)).toBe(10)
    expect(maxSince([0, 100, 200], [50, null, 10], 250)).toBe(50)
    expect(lastOutage([0, 10, 20, 30, 40], [1, 0, 0, 1, 1])).toBe(10)
    expect(lastOutage([0, 10], [1, 1])).toBeNull()
  })
})
