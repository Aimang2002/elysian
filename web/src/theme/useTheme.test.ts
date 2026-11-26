// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { THEME_KEY, resetThemeForTests, resolve, useTheme } from './useTheme'

function systemPrefers(light: boolean): void {
  vi.stubGlobal(
    'matchMedia',
    vi.fn((q: string) => ({
      matches: q.includes('light') ? light : !light,
      media: q,
      addEventListener: () => {},
      removeEventListener: () => {},
    })),
  )
  window.matchMedia = globalThis.matchMedia
}

beforeEach(() => {
  localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
})

describe('theme', () => {
  it('follows the system until the user chooses', () => {
    systemPrefers(true)
    expect(resolve()).toBe('light')
    systemPrefers(false)
    expect(resolve()).toBe('dark')
  })

  it('a stored choice wins over the system', () => {
    systemPrefers(false)
    localStorage.setItem(THEME_KEY, 'light')
    expect(resolve()).toBe('light')
    // Anything else (an old value, junk) is ignored.
    localStorage.setItem(THEME_KEY, 'system')
    expect(resolve()).toBe('dark')
  })

  it('toggling switches <html data-theme> at once and remembers the choice', () => {
    systemPrefers(false)
    resetThemeForTests()
    const { mode, toggle } = useTheme()
    expect(mode.value).toBe('dark')
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    toggle()
    expect(mode.value).toBe('light')
    expect(document.documentElement.getAttribute('data-theme')).toBe('light')
    expect(localStorage.getItem(THEME_KEY)).toBe('light')
    toggle()
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(localStorage.getItem(THEME_KEY)).toBe('dark')
  })

  it('still works when the storage is unavailable', () => {
    systemPrefers(false)
    resetThemeForTests()
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    const { mode, toggle } = useTheme()
    expect(() => toggle()).not.toThrow()
    expect(mode.value).toBe('light')
    vi.restoreAllMocks()
  })
})
