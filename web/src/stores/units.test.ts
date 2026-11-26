import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { OpsEvent, Overview, Sync, UnitView } from '@/api/types'
import { FakeEventSource } from '@/test/fakes'

vi.mock('@/api/client', () => ({
  api: { listUnits: vi.fn(), overview: vi.fn(), getUnit: vi.fn(), unitAction: vi.fn() },
  unitPath: (id: string) => `/units/${id}`,
}))

import { api } from '@/api/client'
import { ApiError } from '@/api/http'

import { useUnitsStore } from './units'

const mocked = vi.mocked(api)

function unit(
  name: string,
  sync: Sync,
  group = 'g',
  phase: UnitView['status']['phase'] = 'running',
): UnitView {
  return {
    id: `local/process/${name}`,
    unit: { metadata: { name, group }, spec: { provider: 'process', enabled: true } },
    status: {
      phase,
      health: 'disabled',
      intent: 'running',
      sync,
      restarts: 0,
      observed_at: '2026-01-01T00:00:00Z',
    },
    capabilities: ['start', 'stop', 'restart'],
    auto_repair: true,
  }
}

const overview: Overview = {
  counts: { total: 0, ok: 0, converging: 0, drifted: 0, held: 0, unknown: 0, should_stop: 0, flapping: 0 },
  groups: [],
  spec_problems: [],
}

function event(id: number, type: string, unitName: string, data: Record<string, unknown>): OpsEvent {
  return { id, type, version: 1, time: '2026-01-01T00:00:00Z', unit: `local/process/${unitName}`, data }
}

beforeEach(() => {
  setActivePinia(createPinia())
  FakeEventSource.reset()
  vi.useFakeTimers()
  vi.clearAllMocks()
  mocked.listUnits.mockResolvedValue([
    unit('web', 'ok'),
    unit('db', 'drifted', 'g', 'stopped'),
    unit('x', 'held', ''),
  ])
  mocked.overview.mockResolvedValue(overview)
})

describe('units store', () => {
  it('loads units and derives counts, problems and groups', async () => {
    const s = useUnitsStore()
    await s.load()
    expect(s.loaded).toBe(true)
    expect(s.counts).toMatchObject({ total: 3, ok: 1, attention: 1, held: 1, busy: 0, unknown: 0 })
    expect(s.list.map((u) => u.unit.metadata.name)).toEqual(['db', 'x', 'web'])
    expect(s.problems.map((u) => u.unit.metadata.name)).toEqual(['db'])
    expect(s.groups[0]).toMatchObject({ name: 'g', abnormal: 1 })
  })

  it('lists what needs attention with the most severe first and never counts a flapping unit as fine', async () => {
    const flapping = unit('flap', 'ok')
    flapping.status = { ...flapping.status, flapping: true }
    mocked.listUnits.mockResolvedValue([
      unit('fine', 'ok'),
      flapping,
      unit('down', 'drifted', 'g', 'stopped'),
      unit('booting', 'converging', 'g', 'starting'),
    ])
    const s = useUnitsStore()
    await s.load()
    // danger (应开未开) before warn (频繁重启); units in progress are not problems.
    expect(s.problems.map((u) => u.unit.metadata.name)).toEqual(['down', 'flap'])
    expect(s.counts).toMatchObject({ total: 4, ok: 1, attention: 2, busy: 1, held: 0, unknown: 0 })
  })

  it('patches state from events at once and coalesces refetches', async () => {
    const s = useUnitsStore()
    await s.load()
    mocked.getUnit.mockResolvedValue(unit('web', 'drifted', 'g', 'exited'))
    s.applyEvent(event(1, 'unit.phase_changed', 'web', { from: 'running', to: 'exited' }))
    s.applyEvent(event(2, 'unit.sync_changed', 'web', { from: 'ok', to: 'drifted' }))
    expect(s.units['local/process/web']?.status).toMatchObject({ phase: 'exited', sync: 'drifted' })
    expect(mocked.getUnit).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(200)
    expect(mocked.getUnit).toHaveBeenCalledTimes(1)
    expect(s.counts.attention).toBe(2)
  })

  it('removes units on spec removal and when a refetch says not found', async () => {
    const s = useUnitsStore()
    await s.load()
    s.applyEvent(event(3, 'unit.spec_changed', 'x', { change: 'removed' }))
    expect(s.units['local/process/x']).toBeUndefined()
    mocked.getUnit.mockRejectedValue(new ApiError(404, 'not_found', 'gone'))
    s.applyEvent(event(4, 'unit.sync_changed', 'web', { from: 'ok', to: 'converging' }))
    await vi.advanceTimersByTimeAsync(200)
    expect(s.units['local/process/web']).toBeUndefined()
  })

  it('adds units announced by the stream', async () => {
    const s = useUnitsStore()
    await s.load()
    mocked.getUnit.mockResolvedValue(unit('new', 'ok'))
    s.applyEvent(event(5, 'unit.spec_changed', 'new', { change: 'added' }))
    await vi.advanceTimersByTimeAsync(200)
    expect(s.units['local/process/new']).toBeDefined()
  })

  it('follows the stream: live status, events, reset and reconnect resync', async () => {
    const s = useUnitsStore()
    await s.load()
    const seen: string[] = []
    s.onEvent((e) => seen.push(e.type))
    s.connect({ factory: (url) => new FakeEventSource(url), refreshDelay: 0 })
    expect(s.connection).toBe('connecting')
    expect(s.stale).toBe(true)
    const src = FakeEventSource.last()
    src.open()
    expect(s.connection).toBe('live')
    expect(s.stale).toBe(false)
    src.emit('job.finished', {
      id: 10,
      type: 'job.finished',
      version: 1,
      time: '2026-01-01T00:00:00Z',
      data: {},
    })
    expect(seen).toEqual(['job.finished'])

    // stream.reset: full resync, then reconnect.
    mocked.listUnits.mockClear()
    src.emit('stream.reset', { reason: 'slow' })
    await vi.advanceTimersByTimeAsync(0)
    expect(mocked.listUnits).toHaveBeenCalledTimes(1)
    const after = FakeEventSource.last()
    expect(after.url).toContain('last_event_id=10')

    // A dropped connection shows as stale, and reconnecting resyncs.
    after.open()
    after.fail()
    expect(s.connection).toBe('reconnecting')
    expect(s.stale).toBe(true)
    mocked.listUnits.mockClear()
    await vi.advanceTimersByTimeAsync(1000)
    FakeEventSource.last().open()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.connection).toBe('live')
    expect(mocked.listUnits).toHaveBeenCalledTimes(1)

    s.disconnect()
    expect(s.connection).toBe('idle')
  })

  it('opens the real EventSource when no factory is injected (production wiring)', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    try {
      const s = useUnitsStore()
      await s.load()
      s.connect()
      expect(FakeEventSource.instances).toHaveLength(1)
      expect(FakeEventSource.last().url).toBe('/api/v1/events/stream')
      FakeEventSource.last().open()
      expect(s.connection).toBe('live')
      s.disconnect()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('follows spec.problems_changed in both directions and resyncs from /overview', async () => {
    const problem = { file: 'broken.yaml', errors: [{ file: 'broken.yaml', line: 3, message: 'bad' }] }
    mocked.overview.mockResolvedValue({ ...overview, spec_problems: [problem] })
    const s = useUnitsStore()
    await s.load()
    expect(s.specProblems).toHaveLength(1)
    s.applyEvent({
      id: 20,
      type: 'spec.problems_changed',
      version: 1,
      time: '2026-01-01T00:00:00Z',
      data: { problems: [], count: 0 },
    })
    expect(s.specProblems).toEqual([])
    s.applyEvent({
      id: 21,
      type: 'spec.problems_changed',
      version: 1,
      time: '2026-01-01T00:00:00Z',
      data: { problems: [problem], count: 1 },
    })
    expect(s.specProblems).toEqual([problem])
    // A resync (reset or reconnect) takes the server's current list.
    mocked.overview.mockResolvedValue({ ...overview, spec_problems: [] })
    await s.resync()
    expect(s.specProblems).toEqual([])
  })

  it('keeps the previous state and exposes the error when a load fails', async () => {
    const s = useUnitsStore()
    await s.load()
    mocked.listUnits.mockRejectedValue(new ApiError(0, 'network_error', 'down'))
    await s.resync()
    expect(s.error).toBeInstanceOf(ApiError)
    expect(s.counts.total).toBe(3)
  })
})
