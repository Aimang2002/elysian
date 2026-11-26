import { describe, expect, it } from 'vitest'

import { primaryActions, type ActionInput } from './primary-action'
import type { PresentInput } from './present'

type S = PresentInput['status']

const all = ['start', 'stop', 'restart', 'logs', 'stats', 'edit', 'delete']

function unit(status: Partial<S>, capabilities: string[] = all, enabled = true): ActionInput {
  return {
    status: { sync: 'ok', phase: 'running', health: 'disabled', ...status } as S,
    unit: { spec: { enabled } },
    capabilities,
  }
}

const shouldRun = { sync: 'drifted', drift: 'should_run', phase: 'stopped' } as const
const shouldStop = { sync: 'drifted', drift: 'should_stop', phase: 'running' } as const
const unhealthy = { sync: 'drifted', drift: 'should_run', phase: 'running', health: 'unhealthy' } as const
const flapping = { flapping: true } as const
const missing = {
  sync: 'drifted',
  drift: 'should_run',
  phase: 'unknown',
  reason_code: 'container_missing',
} as const

// One row per line of the table in design guide section 8.
describe('primaryActions (design guide section 8)', () => {
  it('应开未开 → start', () => {
    expect(primaryActions(unit(shouldRun))).toEqual({ primary: 'start', secondary: null })
  })
  it('不该运行却在运行 → stop', () => {
    expect(primaryActions(unit(shouldStop))).toEqual({ primary: 'stop', secondary: null })
  })
  it('不健康 → restart', () => {
    expect(primaryActions(unit(unhealthy))).toEqual({ primary: 'restart', secondary: null })
  })
  it('频繁重启 → view logs, restart as the secondary button', () => {
    expect(primaryActions(unit(flapping))).toEqual({ primary: 'logs', secondary: 'restart' })
  })
  it('容器不存在 → view details', () => {
    expect(primaryActions(unit(missing))).toEqual({ primary: 'detail', secondary: null })
  })
  it('a source that cannot be asked offers no action', () => {
    expect(
      primaryActions(
        unit({
          sync: 'unknown',
          phase: 'unknown',
          provider_unavailable: true,
          reason_code: 'docker_unavailable',
        }),
      ),
    ).toEqual({ primary: null, secondary: null })
  })
  it('a unit running fine shows no button', () => {
    expect(primaryActions(unit({}))).toEqual({ primary: null, secondary: null })
    expect(primaryActions(unit({ phase: 'exited', completed: true }))).toEqual({
      primary: null,
      secondary: null,
    })
  })
  it('a unit in progress shows no button', () => {
    expect(primaryActions(unit({ sync: 'converging', phase: 'starting' }))).toEqual({
      primary: null,
      secondary: null,
    })
  })
  it('a paused or not-enabled unit offers start where the list wants an action for every row', () => {
    expect(primaryActions(unit({ sync: 'held', phase: 'stopped' }))).toEqual({
      primary: 'start',
      secondary: null,
    })
    expect(primaryActions(unit({ phase: 'stopped' }, all, false))).toEqual({
      primary: 'start',
      secondary: null,
    })
  })

  describe('only offers what the capabilities allow', () => {
    it('without start, a unit that should run opens its page instead', () => {
      expect(primaryActions(unit(shouldRun, ['logs']))).toEqual({ primary: 'detail', secondary: null })
    })
    it('without stop, a unit that should not run opens its page instead', () => {
      expect(primaryActions(unit(shouldStop, ['start']))).toEqual({ primary: 'detail', secondary: null })
    })
    it('without restart, an unhealthy unit opens its page instead', () => {
      expect(primaryActions(unit(unhealthy, ['start', 'stop']))).toEqual({
        primary: 'detail',
        secondary: null,
      })
    })
    it('a flapping unit without logs opens its page; without restart it has no secondary button', () => {
      expect(primaryActions(unit(flapping, ['restart']))).toEqual({ primary: 'detail', secondary: 'restart' })
      expect(primaryActions(unit(flapping, ['logs']))).toEqual({ primary: 'logs', secondary: null })
      expect(primaryActions(unit(flapping, []))).toEqual({ primary: 'detail', secondary: null })
    })
    it('a paused unit without start has nothing to offer', () => {
      expect(primaryActions(unit({ sync: 'held', phase: 'stopped' }, ['logs']))).toEqual({
        primary: null,
        secondary: null,
      })
    })
  })

  it('never reads the provider: the same status and capabilities give the same answer', () => {
    const a = unit(flapping)
    const b = { ...unit(flapping), unit: { spec: { enabled: true, provider: 'docker' } } }
    expect(primaryActions(a)).toEqual(primaryActions(b))
  })
})
