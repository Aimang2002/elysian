import { describe, expect, it } from 'vitest'

import { pageCount, pageItems, parsePage, parseSize } from './pager'

describe('pager arithmetic', () => {
  it('counts pages, at least one', () => {
    expect(pageCount(0, 50)).toBe(1)
    expect(pageCount(50, 50)).toBe(1)
    expect(pageCount(51, 50)).toBe(2)
    expect(pageCount(101, 20)).toBe(6)
  })

  it('shows the first, the last and two pages on each side of the current one', () => {
    expect(pageItems(1, 1)).toEqual([1])
    expect(pageItems(1, 5)).toEqual([1, 2, 3, 4, 5])
    expect(pageItems(1, 10)).toEqual([1, 2, 3, 'gap', 10])
    expect(pageItems(6, 20)).toEqual([1, 'gap', 4, 5, 6, 7, 8, 'gap', 20])
    expect(pageItems(20, 20)).toEqual([1, 'gap', 18, 19, 20])
    // A gap of one page shows the page.
    expect(pageItems(5, 10)).toEqual([1, 2, 3, 4, 5, 6, 7, 'gap', 10])
  })

  it('reads page and size from the address bar, ignoring nonsense', () => {
    expect(parsePage('3')).toBe(3)
    expect(parsePage('0')).toBe(1)
    expect(parsePage('x')).toBe(1)
    expect(parsePage(undefined)).toBe(1)
    expect(parseSize('20')).toBe(20)
    expect(parseSize('30')).toBeUndefined()
    expect(parseSize(100)).toBe(100)
  })
})
