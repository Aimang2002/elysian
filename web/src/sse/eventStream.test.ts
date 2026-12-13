import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { OpsEvent } from '@/api/types'
import { FakeEventSource } from '@/test/fakes'

import { EventStream, type StreamStatus } from './eventStream'

function ev(id: number, type = 'unit.sync_changed'): OpsEvent {
  return {
    id,
    type,
    version: 1,
    time: '2026-01-01T00:00:00Z',
    unit: 'local/process/a',
    data: { from: 'ok', to: 'drifted' },
  }
}

function setup() {
  const events: OpsEvent[] = []
  const statuses: StreamStatus[] = []
  const opened: boolean[] = []
  const onReset = vi.fn()
  const s = new EventStream({
    url: '/api/v1/events/stream',
    factory: (url) => new FakeEventSource(url),
    onEvent: (e) => events.push(e),
    onStatus: (st) => statuses.push(st),
    onReset,
    onOpen: (r) => opened.push(r),
    backoff: [100, 200, 400],
  })
  return { s, events, statuses, opened, onReset }
}

beforeEach(() => {
  FakeEventSource.reset()
  vi.useFakeTimers()
})

describe('EventStream', () => {
  it('goes live, delivers events and tracks the last event id', () => {
    const { s, events, statuses } = setup()
    s.start()
    const src = FakeEventSource.last()
    expect(src.url).toBe('/api/v1/events/stream')
    src.open()
    src.emit('unit.sync_changed', ev(7))
    src.emit('job.finished', ev(9, 'job.finished'))
    expect(events.map((e) => e.id)).toEqual([7, 9])
    expect(s.lastEventId).toBe(9)
    expect(statuses).toEqual(['connecting', 'live'])
  })

  it('reconnects with backoff and resumes from the last event id', () => {
    const { s, statuses, opened } = setup()
    s.start()
    const first = FakeEventSource.last()
    first.open()
    first.emit('unit.phase_changed', ev(12))
    first.fail()
    expect(first.closed).toBe(true)
    expect(statuses.at(-1)).toBe('reconnecting')
    vi.advanceTimersByTime(99)
    expect(FakeEventSource.instances).toHaveLength(1)
    vi.advanceTimersByTime(1)
    const second = FakeEventSource.last()
    expect(second.url).toBe('/api/v1/events/stream?last_event_id=12')
    second.fail()
    vi.advanceTimersByTime(199)
    expect(FakeEventSource.instances).toHaveLength(2)
    vi.advanceTimersByTime(1)
    const third = FakeEventSource.last()
    third.open()
    expect(statuses.at(-1)).toBe('live')
    expect(opened).toEqual([false, true])
    // After a successful open the backoff starts over.
    third.fail()
    vi.advanceTimersByTime(100)
    expect(FakeEventSource.instances).toHaveLength(4)
  })

  it('caps the backoff at its last value', () => {
    const { s } = setup()
    s.start()
    for (let i = 0; i < 5; i++) {
      FakeEventSource.last().fail()
      vi.advanceTimersByTime(400)
    }
    expect(FakeEventSource.instances).toHaveLength(6)
  })

  it('handles stream.reset: resync callback, then an immediate reconnect from the last id', () => {
    const { s, onReset } = setup()
    s.start()
    const src = FakeEventSource.last()
    src.open()
    src.emit('unit.sync_changed', ev(30))
    src.emit('stream.reset', { reason: 'slow' })
    expect(onReset).toHaveBeenCalledTimes(1)
    expect(src.closed).toBe(true)
    expect(FakeEventSource.last().url).toBe('/api/v1/events/stream?last_event_id=30')
  })

  it('ignores events of a replaced connection and stops reconnecting after stop()', () => {
    const { s, events, statuses } = setup()
    s.start()
    const old = FakeEventSource.last()
    old.fail()
    old.emit('unit.sync_changed', ev(5))
    expect(events).toHaveLength(0)
    s.stop()
    vi.advanceTimersByTime(10_000)
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(statuses.at(-1)).toBe('idle')
  })

  it('uses its defaults when optional fields are passed as undefined', () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    try {
      const statuses: StreamStatus[] = []
      const s = new EventStream({
        url: '/x',
        factory: undefined,
        backoff: undefined,
        timers: undefined,
        onEvent: () => {},
        onReset: () => {},
        onStatus: (st) => statuses.push(st),
      })
      s.start()
      FakeEventSource.last().open()
      expect(statuses).toEqual(['connecting', 'live'])
      FakeEventSource.last().fail()
      vi.advanceTimersByTime(1000)
      expect(FakeEventSource.instances).toHaveLength(2)
      s.stop()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('skips malformed data', () => {
    const { s, events } = setup()
    s.start()
    FakeEventSource.last().emitRaw('unit.sync_changed', 'not json')
    expect(events).toHaveLength(0)
  })

  it('stops instead of retrying once the session has ended', async () => {
    const check = vi.fn<() => Promise<boolean>>().mockResolvedValue(false)
    const statuses: StreamStatus[] = []
    const s = new EventStream({
      url: '/api/v1/events/stream',
      factory: (url) => new FakeEventSource(url),
      onEvent: () => {},
      onStatus: (st) => statuses.push(st),
      onReset: () => {},
      backoff: [100],
      check,
    })
    s.start()
    FakeEventSource.last().fail()
    await vi.runAllTimersAsync()
    expect(check).toHaveBeenCalledTimes(1)
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(s.currentStatus).toBe('idle')
  })

  it('retries when the session check passes or cannot answer', async () => {
    const check = vi
      .fn<() => Promise<boolean>>()
      .mockResolvedValueOnce(true)
      .mockRejectedValueOnce(new Error('offline'))
    const s = new EventStream({
      url: '/api/v1/events/stream',
      factory: (url) => new FakeEventSource(url),
      onEvent: () => {},
      onStatus: () => {},
      onReset: () => {},
      backoff: [100],
      check,
    })
    s.start()
    FakeEventSource.last().fail()
    await vi.advanceTimersByTimeAsync(100)
    expect(FakeEventSource.instances).toHaveLength(2)
    FakeEventSource.last().fail()
    await vi.advanceTimersByTimeAsync(100)
    expect(FakeEventSource.instances).toHaveLength(3)
    expect(check).toHaveBeenCalledTimes(2)
    s.stop()
  })
})
