import { describe, expect, it } from 'vitest'

import type { UnitView } from '@/api/types'
import { i18n } from '@/i18n'

import { describeUnit, rowMeta } from './describe'

const { t, te } = i18n.global as unknown as {
  t: (k: string, v?: Record<string, unknown>) => string
  te: (k: string) => boolean
}

function unit(status: Partial<UnitView['status']>, enabled = true): UnitView {
  return {
    id: 'local/process/x',
    unit: { metadata: { name: 'x' }, spec: { provider: 'process', enabled } },
    status: {
      phase: 'running',
      health: 'disabled',
      intent: 'running',
      sync: 'ok',
      restarts: 0,
      observed_at: '2026-01-01T00:00:00Z',
      ...status,
    },
    capabilities: [],
    auto_repair: false,
  } as UnitView
}

const NOW = Date.parse('2026-01-04T14:00:00Z')

describe('describeUnit', () => {
  it('says how often a crash-looping unit restarted and how it last exited', () => {
    const u = unit({
      flapping: true,
      recent_restarts: 4,
      restart_window_seconds: 600,
      exit: { reason: 'exited', code: 1, at: '2026-01-01T00:00:00Z' },
    })
    expect(describeUnit(u, t, te)).toBe('10 分钟内重启 4 次，最近一次退出码 1')
    // A signal or an unknown exit has no code to name.
    u.status.exit = { reason: 'signaled', code: null, signal: 'SIGKILL', at: '2026-01-01T00:00:00Z' }
    expect(describeUnit(u, t, te)).toBe('10 分钟内重启 4 次')
  })

  it('explains a unit that runs although it should not, and an unhealthy one', () => {
    expect(describeUnit(unit({ sync: 'drifted', drift: 'should_stop' }), t, te)).toContain('不该运行')
    expect(describeUnit(unit({ sync: 'drifted', drift: 'should_run', health: 'unhealthy' }), t, te)).toBe(
      '在运行，但健康检查没有通过',
    )
  })

  it('uses the localised reason, never the server text, and falls back to the phase', () => {
    const failed = unit({
      sync: 'drifted',
      drift: 'should_run',
      phase: 'failed',
      reason_code: 'start_failed',
      reason_params: { cause: 'executable_missing', path: '/srv/x' },
      message: 'stat /srv/x: no such file or directory',
    })
    expect(describeUnit(failed, t, te)).toBe('启动失败：找不到可执行文件 /srv/x')
    expect(describeUnit(unit({ sync: 'drifted', drift: 'should_run', phase: 'stopped' }), t, te)).toBe(
      '应该在运行，现在已停止',
    )
  })

  it('has nothing to add for a unit that is fine', () => {
    expect(describeUnit(unit({}), t, te)).toBe('')
  })
})

describe('rowMeta', () => {
  it('shows the cause for rows that need attention', () => {
    expect(rowMeta(unit({ sync: 'drifted', drift: 'should_stop' }), NOW, t, te)).toContain('不该运行')
  })

  it('shows the uptime of a running unit, with "健康" when its health check passes', () => {
    const started = '2026-01-01T11:30:00Z'
    expect(rowMeta(unit({ started_at: started }), NOW, t, te)).toBe('已运行 3 天 2 小时')
    expect(rowMeta(unit({ started_at: started, health: 'healthy' }), NOW, t, te)).toBe(
      '健康 · 已运行 3 天 2 小时',
    )
  })

  it('names what a quiet unit that is not running is doing', () => {
    expect(rowMeta(unit({ sync: 'held', phase: 'stopped' }), NOW, t, te)).toBe('开机自启，已手动停止')
    expect(rowMeta(unit({ phase: 'stopped' }, false), NOW, t, te)).toBe('没有开启开机自启')
    expect(rowMeta(unit({ phase: 'exited', completed: true }), NOW, t, te)).toBe('已完成')
    expect(rowMeta(unit({ sync: 'converging', phase: 'starting' }), NOW, t, te)).toBe('启动中')
  })

  it('ignores a start time that is not a real time', () => {
    expect(rowMeta(unit({ started_at: '0001-01-01T00:00:00Z' }), NOW, t, te)).toBe('运行中')
  })
})
