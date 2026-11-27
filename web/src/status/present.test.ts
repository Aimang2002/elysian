import { describe, expect, it } from 'vitest'

import type { UnitStatus } from '@/api/types'

import { compareAttention, countGroups, occurredAt, present, type PresentInput } from './present'

type S = PresentInput['status']

function input(status: Partial<S>, enabled = true): PresentInput {
  return {
    status: { sync: 'ok', phase: 'running', health: 'disabled', ...status } as S,
    unit: { spec: { enabled } },
  }
}

// One row per line of the table in design guide section 5 (plus the
// precedence rules between them).
const rows: Array<{
  name: string
  in: PresentInput
  key: string
  tone: string
  group: string
  label: string
}> = [
  {
    name: 'ok, running',
    in: input({}),
    key: 'ok',
    tone: 'ok',
    group: 'ok',
    label: 'present.label.ok',
  },
  {
    name: 'ok, a one-off task that completed',
    in: input({ phase: 'exited', completed: true }),
    key: 'completed',
    tone: 'ok',
    group: 'ok',
    label: 'present.label.completed',
  },
  {
    name: 'drifted + should_run (stopped)',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'stopped' }),
    key: 'should_run',
    tone: 'danger',
    group: 'attention',
    label: 'present.label.should_run',
  },
  {
    name: 'drifted without a drift kind counts as should_run',
    in: input({ sync: 'drifted', phase: 'failed' }),
    key: 'should_run',
    tone: 'danger',
    group: 'attention',
    label: 'present.label.should_run',
  },
  {
    name: 'drifted + should_stop',
    in: input({ sync: 'drifted', drift: 'should_stop' }),
    key: 'should_stop',
    tone: 'warn',
    group: 'attention',
    label: 'present.label.should_stop',
  },
  {
    name: 'flapping while running',
    in: input({ flapping: true }),
    key: 'flapping',
    tone: 'warn',
    group: 'attention',
    label: 'present.label.flapping',
  },
  {
    name: 'flapping while waiting to retry is still flapping, not "进行中"',
    in: input({ sync: 'converging', phase: 'backoff', flapping: true }),
    key: 'flapping',
    tone: 'warn',
    group: 'attention',
    label: 'present.label.flapping',
  },
  {
    name: 'running but unhealthy',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'running', health: 'unhealthy' }),
    key: 'unhealthy',
    tone: 'danger',
    group: 'attention',
    label: 'present.label.unhealthy',
  },
  {
    name: 'converging, starting',
    in: input({ sync: 'converging', phase: 'starting' }),
    key: 'starting',
    tone: 'busy',
    group: 'busy',
    label: 'present.label.starting',
  },
  {
    name: 'converging, running with the health check still starting',
    in: input({ sync: 'converging', phase: 'running', health: 'starting' }),
    key: 'starting',
    tone: 'busy',
    group: 'busy',
    label: 'present.label.starting',
  },
  {
    name: 'converging, stopping',
    in: input({ sync: 'converging', phase: 'stopping' }),
    key: 'stopping',
    tone: 'busy',
    group: 'busy',
    label: 'present.label.stopping',
  },
  {
    name: 'converging, waiting to retry',
    in: input({ sync: 'converging', phase: 'backoff' }),
    key: 'retrying',
    tone: 'busy',
    group: 'busy',
    label: 'present.label.retrying',
  },
  {
    name: 'held',
    in: input({ sync: 'held', phase: 'stopped' }),
    key: 'held',
    tone: 'muted',
    group: 'held',
    label: 'present.label.held',
  },
  {
    name: 'unknown, the source is unavailable',
    in: input({
      sync: 'unknown',
      phase: 'unknown',
      provider_unavailable: true,
      reason_code: 'docker_unavailable',
    }),
    key: 'unknown',
    tone: 'unknown',
    group: 'unknown',
    label: 'present.label.unknown',
  },
  {
    name: 'unknown without any reason',
    in: input({ sync: 'unknown', phase: 'unknown' }),
    key: 'unknown',
    tone: 'unknown',
    group: 'unknown',
    label: 'present.label.unknown',
  },
  {
    name: 'unknown for a known cause (the container does not exist): labelled by the reason',
    in: input({ sync: 'unknown', phase: 'unknown', reason_code: 'container_missing' }),
    key: 'reason',
    tone: 'danger',
    group: 'attention',
    label: 'present.reason.container_missing',
  },
  {
    name: 'drifted because the container does not exist: labelled by the reason',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'unknown', reason_code: 'container_missing' }),
    key: 'reason',
    tone: 'danger',
    group: 'attention',
    label: 'present.reason.container_missing',
  },
  {
    name: 'drifted because the systemd unit does not exist: labelled by the reason',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'unknown', reason_code: 'unit_not_found' }),
    key: 'reason',
    tone: 'danger',
    group: 'attention',
    label: 'present.reason.unit_not_found',
  },
  {
    name: 'a missing object is a problem even when the unit is held or not enabled',
    in: input({ sync: 'held', phase: 'unknown', reason_code: 'unit_not_found' }, false),
    key: 'reason',
    tone: 'danger',
    group: 'attention',
    label: 'present.reason.unit_not_found',
  },
  {
    name: 'drifted but waiting for a dependency: in progress, not a problem of its own',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'stopped', waiting_for: 'db' }),
    key: 'waiting',
    tone: 'busy',
    group: 'busy',
    label: 'present.label.waiting',
  },
  {
    name: 'systemd unreachable: unknown, not a problem of the unit',
    in: input({
      sync: 'unknown',
      phase: 'unknown',
      provider_unavailable: true,
      reason_code: 'systemd_unavailable',
    }),
    key: 'unknown',
    tone: 'unknown',
    group: 'unknown',
    label: 'present.label.unknown',
  },
  {
    name: 'a start failure keeps 应开未开; its cause is the explanation',
    in: input({ sync: 'drifted', drift: 'should_run', phase: 'failed', reason_code: 'start_failed' }),
    key: 'should_run',
    tone: 'danger',
    group: 'attention',
    label: 'present.label.should_run',
  },
  {
    name: 'not enabled and stopped',
    in: input({ phase: 'stopped' }, false),
    key: 'disabled',
    tone: 'muted',
    group: 'ok',
    label: 'present.label.disabled',
  },
  {
    name: 'not enabled but running is simply running (it would be drifted otherwise)',
    in: input({ phase: 'running' }, false),
    key: 'ok',
    tone: 'ok',
    group: 'ok',
    label: 'present.label.ok',
  },
  {
    name: 'a unit without spec information counts as enabled',
    in: { status: { sync: 'ok', phase: 'stopped', health: 'disabled' } },
    key: 'ok',
    tone: 'ok',
    group: 'ok',
    label: 'present.label.ok',
  },
]

describe('present (design guide section 5)', () => {
  for (const r of rows) {
    it(r.name, () => {
      const p = present(r.in)
      expect({ key: p.key, tone: p.tone, group: p.group, label: p.label }).toEqual({
        key: r.key,
        tone: r.tone,
        group: r.group,
        label: r.label,
      })
    })
  }

  it('takes precedence in the documented order: unknown, drifted, flapping, converging, held', () => {
    // A source that cannot be asked hides a stale flapping flag.
    expect(
      present(
        input({
          sync: 'unknown',
          flapping: true,
          provider_unavailable: true,
          reason_code: 'docker_unavailable',
        }),
      ).key,
    ).toBe('unknown')
    // A drifted unit stays drifted even when it also flaps.
    expect(
      present(input({ sync: 'drifted', drift: 'should_run', phase: 'stopped', flapping: true })).key,
    ).toBe('should_run')
  })

  it('ranks danger before warn and gives everything else the lowest severity', () => {
    expect(present(input({ sync: 'drifted', phase: 'stopped' })).severity).toBe(0)
    expect(present(input({ flapping: true })).severity).toBe(1)
    expect(present(input({})).severity).toBe(2)
    expect(present(input({ sync: 'held', phase: 'stopped' })).severity).toBe(2)
  })

  it('counts every unit in exactly one group', () => {
    const units = rows.map((r) => r.in)
    const c = countGroups(units)
    expect(c.total).toBe(units.length)
    expect(c.ok + c.attention + c.busy + c.held + c.unknown).toBe(units.length)
    expect(c.attention).toBe(rows.filter((r) => r.group === 'attention').length)
  })

  it('sorts attention by severity, then the most recent first', () => {
    const mk = (flapping: boolean, at: number) => ({
      presentation: present(
        flapping ? input({ flapping: true }) : input({ sync: 'drifted', phase: 'stopped' }),
      ),
      at,
    })
    const list = [mk(true, 300), mk(false, 100), mk(false, 200), mk(true, 400)]
    list.sort(compareAttention)
    expect(list.map((x) => [x.presentation.key, x.at])).toEqual([
      ['should_run', 200],
      ['should_run', 100],
      ['flapping', 400],
      ['flapping', 300],
    ])
  })

  it('dates the trouble by the last exit, else the last start, else the observation', () => {
    const base: Pick<UnitStatus, 'exit' | 'started_at' | 'observed_at'> = {
      observed_at: '2026-01-03T00:00:00Z',
    }
    expect(occurredAt(base)).toBe(Date.parse('2026-01-03T00:00:00Z'))
    expect(occurredAt({ ...base, started_at: '2026-01-02T00:00:00Z' })).toBe(
      Date.parse('2026-01-02T00:00:00Z'),
    )
    expect(
      occurredAt({
        ...base,
        started_at: '2026-01-02T00:00:00Z',
        exit: { reason: 'exited', code: 1, at: '2026-01-02T12:00:00Z' },
      }),
    ).toBe(Date.parse('2026-01-02T12:00:00Z'))
    expect(occurredAt({ observed_at: 'not a date' })).toBe(0)
  })
})
