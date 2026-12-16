import { describe, expect, it } from 'vitest'

import { RING_C, RING_GAP, ringArcs } from './ring'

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
