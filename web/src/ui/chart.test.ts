import { describe, expect, it } from 'vitest'

import { fmt, isolatedIndices, niceMax, snapWindow, timeSplits, withUnit } from './chart'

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

describe('snapWindow', () => {
  // UTC+8, the 1-hour range: a label every 15 minutes.
  const offset = 8 * 3600
  const at = (h: number, m: number, s = 0) => Date.UTC(2026, 11, 16, h - 8, m, s) / 1000
  it('ends at the next label, so the labels stay put while samples arrive', () => {
    const w = snapWindow(at(12, 41, 5), 3600, 900, offset)
    expect(w).toEqual([at(11, 45), at(12, 45)])
    // Samples every 5 s until 12:45 keep the same window.
    for (let s = at(12, 41, 10); s <= at(12, 45); s += 5) expect(snapWindow(s, 3600, 900, offset)).toEqual(w)
    // The next sample moves the axis on by one step.
    expect(snapWindow(at(12, 45, 5), 3600, 900, offset)).toEqual([at(12, 0), at(13, 0)])
  })
  it('keeps the window and puts both ends on labels', () => {
    const cases: Array<[number, number]> = [
      [120, 30],
      [21600, 3600],
      [86400, 21600],
      [604800, 86400],
    ]
    for (const [win, step] of cases) {
      const [a, b] = snapWindow(at(12, 41, 7), win, step, offset)
      expect(b - a).toBe(win)
      expect(timeSplits(a, b, step, offset)[0]).toBe(a)
      expect(timeSplits(a, b, step, offset).at(-1)).toBe(b)
      expect(b).toBeGreaterThanOrEqual(at(12, 41, 7))
      expect(b - at(12, 41, 7)).toBeLessThan(step)
    }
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
