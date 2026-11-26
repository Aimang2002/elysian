import { describe, expect, it } from 'vitest'

import { i18n } from '@/i18n'

import { formatPoint, formatSpan, pad2 } from './format'

const t = i18n.global.t as (k: string, v?: Record<string, unknown>) => string

describe('formatSpan (design guide section 9)', () => {
  const cases: Array<[number, string]> = [
    [0, '不到 1 分钟'],
    [59, '不到 1 分钟'],
    [60, '1 分钟'],
    [5 * 60 + 30, '5 分钟'],
    [3600, '1 小时'],
    [2 * 3600 + 5 * 60, '2 小时 5 分钟'],
    [86400, '1 天'],
    [3 * 86400 + 2 * 3600 + 59 * 60, '3 天 2 小时'],
    [-5, '不到 1 分钟'],
  ]
  for (const [s, want] of cases) it(`${s} s → ${want}`, () => expect(formatSpan(s, t)).toBe(want))
})

describe('formatPoint', () => {
  const now = new Date(2026, 10, 26, 12, 0).getTime()
  it('omits the year within this year', () => {
    expect(formatPoint(new Date(2026, 10, 23, 18, 17).toISOString(), t, now)).toBe('11 月 23 日 18:17')
    expect(formatPoint(new Date(2026, 0, 2, 3, 4).toISOString(), t, now)).toBe('1 月 2 日 03:04')
  })
  it('writes the full date for another year', () => {
    expect(formatPoint(new Date(2025, 11, 31, 23, 59).toISOString(), t, now)).toBe(
      '2025 年 12 月 31 日 23:59',
    )
  })
  it('is empty for no time or a zero time', () => {
    expect(formatPoint(undefined, t, now)).toBe('')
    expect(formatPoint('0001-01-01T00:00:00Z', t, now)).toBe('')
    expect(formatPoint('garbage', t, now)).toBe('')
  })
})

describe('pad2', () => {
  it('pads to two digits and leaves larger numbers alone', () => {
    expect([0, 3, 12, 100].map(pad2)).toEqual(['00', '03', '12', '100'])
  })
})
