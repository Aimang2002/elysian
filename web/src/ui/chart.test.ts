import { describe, expect, it } from 'vitest'

import { fmt, isolatedIndices, niceMax, timeSplits, withUnit } from './chart'

describe('niceMax', () => {
  it('rounds the data maximum up to 1, 2, 2.5, 5 or 10 times a power of ten, with a little headroom', () => {
    const cases: Array<[number, number]> = [
      [0, 1],
      [-3, 1],
      [0.3, 0.5],
      [0.9, 1],
      [1.2, 2],
      [2.4, 2.5],
      [2.5, 5], // 2.5 * 1.05 does not fit 2.5
      [4.9, 5],
      [6.2, 10],
      [8, 10],
      [12, 20],
      [47, 50],
      [412, 500],
      [980, 1000],
    ]
    for (const [max, want] of cases) expect(niceMax(max), String(max)).toBe(want)
  })
})

describe('timeSplits', () => {
  it('puts labels on multiples of the step in local time', () => {
    // UTC+8: 08:00 local is 00:00 UTC. Window 10:00-12:00 local, a label every hour.
    const offset = 8 * 3600
    const utc = (h: number) => Date.UTC(2026, 10, 26, h) / 1000
    const min = utc(2) // 10:00 local
    const max = utc(4) // 12:00 local
    expect(timeSplits(min, max, 3600, offset)).toEqual([utc(2), utc(3), utc(4)])
    // Every 15 minutes: five labels, the first exactly at the window start.
    expect(timeSplits(min, max, 900, offset)).toHaveLength(9)
    // Not aligned at the start: the first label is the next multiple.
    expect(timeSplits(min + 10, max, 3600, offset)).toEqual([utc(3), utc(4)])
  })
})

describe('number formats', () => {
  it('fmt keeps one decimal for small fractions and integers otherwise', () => {
    expect([0, 2.4, 3, 12.34, 99.95, 100.4, 412.6].map(fmt)).toEqual([
      '0',
      '2.4',
      '3',
      '12.3',
      '100',
      '100',
      '413',
    ])
  })
  it('withUnit attaches the unit as the design shows it', () => {
    expect(withUnit(2.4, '%')).toBe('2.4%')
    expect(withUnit(412, 'MB')).toBe('412 MB')
  })
})

describe('isolatedIndices', () => {
  it('finds the values that no neighbour joins, so they can be drawn as points', () => {
    expect(isolatedIndices([5])).toEqual([0])
    expect(isolatedIndices([null, 5, null])).toEqual([1])
    expect(isolatedIndices([1, 2, null, 3, null, null, 4, 5])).toEqual([3])
    expect(isolatedIndices([1, 2, 3])).toEqual([])
    expect(isolatedIndices([null, null])).toEqual([])
    expect(isolatedIndices([])).toEqual([])
    expect(isolatedIndices([7, null, 8])).toEqual([0, 2])
  })
})
