// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/client', () => ({ api: { sparklines: vi.fn() } }))

import { api } from '@/api/client'

import { SPARKLINE_POLL_MS, useSparklinesStore } from './sparklines'

const mocked = vi.mocked(api)

function setHidden(hidden: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  vi.clearAllMocks()
  mocked.sparklines.mockResolvedValue({ window: '1h', points: 24, units: { 'local/process/a': [1, null] } })
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
})
afterEach(() => {
  vi.useRealTimers()
})

describe('sparklines store', () => {
  it('loads once at once, then every 30 seconds, in one request each time', async () => {
    const s = useSparklinesStore()
    const stop = s.watch()
    await vi.advanceTimersByTimeAsync(0)
    expect(mocked.sparklines).toHaveBeenCalledTimes(1)
    expect(s.byUnit['local/process/a']).toEqual([1, null])
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS)
    expect(mocked.sparklines).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS)
    expect(mocked.sparklines).toHaveBeenCalledTimes(3)
    stop()
  })

  it('stops polling while the page is hidden and fetches at once when it is shown again', async () => {
    const s = useSparklinesStore()
    const stop = s.watch()
    await vi.advanceTimersByTimeAsync(0)
    expect(mocked.sparklines).toHaveBeenCalledTimes(1)

    setHidden(true)
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS * 4)
    expect(mocked.sparklines).toHaveBeenCalledTimes(1)

    setHidden(false)
    await vi.advanceTimersByTimeAsync(0)
    expect(mocked.sparklines).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS)
    expect(mocked.sparklines).toHaveBeenCalledTimes(3)
    stop()
  })

  it('does not fetch at all when the page starts hidden', async () => {
    setHidden(true)
    const s = useSparklinesStore()
    const stop = s.watch()
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS * 2)
    expect(mocked.sparklines).not.toHaveBeenCalled()
    stop()
  })

  it('stops for good when the last page that watches goes away', async () => {
    const s = useSparklinesStore()
    const a = s.watch()
    const b = s.watch()
    await vi.advanceTimersByTimeAsync(0)
    a()
    a() // idempotent
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS)
    expect(mocked.sparklines).toHaveBeenCalledTimes(2)
    b()
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS * 3)
    expect(mocked.sparklines).toHaveBeenCalledTimes(2)
  })

  it('keeps the last curves when a refresh fails', async () => {
    const s = useSparklinesStore()
    const stop = s.watch()
    await vi.advanceTimersByTimeAsync(0)
    mocked.sparklines.mockRejectedValue(new Error('offline'))
    await vi.advanceTimersByTimeAsync(SPARKLINE_POLL_MS)
    expect(s.byUnit['local/process/a']).toEqual([1, null])
    stop()
  })
})
