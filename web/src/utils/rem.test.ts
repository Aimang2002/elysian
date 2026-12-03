import { afterEach, describe, expect, it } from 'vitest'

import { remOf, remPx, rootPx } from './rem'

describe('rem helpers', () => {
  afterEach(() => {
    delete (globalThis as { document?: unknown }).document
    delete (globalThis as { getComputedStyle?: unknown }).getComputedStyle
  })

  it('uses 16px when there is no document', () => {
    expect(rootPx()).toBe(16)
    expect(remPx(10.5)).toBe(168)
  })

  it('follows the root font size', () => {
    ;(globalThis as { document?: unknown }).document = { documentElement: {} }
    ;(globalThis as { getComputedStyle?: unknown }).getComputedStyle = () => ({ fontSize: '20px' })
    expect(rootPx()).toBe(20)
    expect(remPx(10.5)).toBe(210)
  })

  it('falls back to 16px when the size cannot be read', () => {
    ;(globalThis as { document?: unknown }).document = { documentElement: {} }
    ;(globalThis as { getComputedStyle?: unknown }).getComputedStyle = () => ({ fontSize: '' })
    expect(rootPx()).toBe(16)
  })

  it('writes old pixel sizes as rem', () => {
    expect(remOf(96)).toBe('6rem')
    expect(remOf(13)).toBe('0.8125rem')
  })
})
