import { describe, expect, it } from 'vitest'

import { verdictOf } from './verdict'

const counts = (c: Partial<Record<'ok' | 'attention' | 'busy' | 'held' | 'unknown', number>>) => ({
  ok: 0,
  attention: 0,
  busy: 0,
  held: 0,
  unknown: 0,
  ...c,
})

describe('verdictOf', () => {
  it('is SERENE when nothing needs attention, counting the units that are fine', () => {
    expect(verdictOf({ counts: counts({ ok: 7, held: 2 }), unreachable: [] })).toEqual({
      kind: 'nominal',
      eyebrow: 'REALM · SERENE',
      tone: 'ok',
      sentence: { key: 'overview.verdict.nominal', count: 7 },
    })
  })

  it('is ATTENTION when something needs attention, counting those units', () => {
    expect(verdictOf({ counts: counts({ ok: 3, attention: 2 }), unreachable: [] })).toMatchObject({
      kind: 'attention',
      eyebrow: 'REALM · ATTENTION',
      tone: 'warn',
      sentence: { key: 'overview.verdict.attention', count: 2 },
    })
  })

  it('is DEGRADED when a source cannot be asked, counting the units that are unknown', () => {
    expect(
      verdictOf({
        counts: counts({ ok: 1, unknown: 5, attention: 1 }),
        unreachable: [
          { provider: 'docker', units: 3 },
          { provider: 'systemd', units: 2 },
        ],
      }),
    ).toMatchObject({ kind: 'degraded', eyebrow: 'REALM · DEGRADED', sentence: { count: 5 } })
  })

  it('treats units still in progress as fine', () => {
    expect(verdictOf({ counts: counts({ ok: 2, busy: 1 }), unreachable: [] }).kind).toBe('nominal')
  })
})
