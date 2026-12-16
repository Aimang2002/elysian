import { describe, expect, it } from 'vitest'

import { foldRanked, RING_C, RING_GAP, ringArcs } from './ring'

const seg = (key: string, value: number) => ({ key, label: key, value, color: 'red' })

describe('ringArcs', () => {
  it('splits the whole circle by share, in order, clockwise', () => {
    const a = ringArcs([seg('a', 1), seg('b', 3)])
    expect(a.map((x) => x.key)).toEqual(['a', 'b'])
    expect(a[0]!.len + a[1]!.len).toBeCloseTo(RING_C)
    expect(a[0]!.len).toBeCloseTo(RING_C / 4)
    expect(a[0]!.offset).toBe(-0)
    expect(a[1]!.offset).toBeCloseTo(-RING_C / 4)
    expect(parseFloat(a[0]!.dash)).toBeCloseTo(RING_C / 4 - RING_GAP, 1)
  })
  it('leaves no gap for a single segment', () => {
    const a = ringArcs([seg('a', 5), seg('b', 0)])
    expect(a).toHaveLength(1)
    expect(parseFloat(a[0]!.dash)).toBeCloseTo(RING_C, 1)
  })
  it('draws nothing when everything is zero or missing', () => {
    expect(ringArcs([seg('a', 0), seg('b', NaN)])).toEqual([])
    expect(ringArcs([])).toEqual([])
  })
  it('never draws a negative length for a sliver', () => {
    const a = ringArcs([seg('a', 1e-6), seg('b', 1)])
    expect(parseFloat(a[0]!.dash)).toBe(0)
  })
})

describe('foldRanked', () => {
  const fmt = (v: number) => `${v}`
  const items = [1, 2, 3, 4, 5, 6].map((v) => ({ key: `u${v}`, label: `u${v}`, value: v }))
  it('keeps four colours and folds the rest into other', () => {
    const s = foldRanked(items, 10, '其它', fmt)
    expect(s.map((x) => x.key)).toEqual(['u1', 'u2', 'u3', 'u4', 'other'])
    expect(s[4]!.value).toBe(5 + 6 + 10)
    expect(s[4]!.color).toBe('var(--muted)')
    expect(s[0]!.color).toBe('var(--series-1)')
  })
  it('drops an empty other', () => {
    expect(foldRanked(items.slice(0, 2), 0, '其它', fmt).map((x) => x.key)).toEqual(['u1', 'u2'])
  })
})
