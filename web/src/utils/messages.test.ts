import { describe, expect, it } from 'vitest'

import { i18n } from '@/i18n'

import { capabilityNoteText, jobActionLabel } from './messages'

const { t, te } = i18n.global as unknown as {
  t: (k: string, v?: Record<string, unknown>) => string
  te: (k: string) => boolean
}

describe('jobActionLabel', () => {
  it('translates every action by its dotted name, never showing the raw name', () => {
    const want: Record<string, string> = {
      'unit.start': '启动',
      'unit.stop': '停止',
      'unit.restart': '重启',
      'unit.apply': '应用配置',
      'unit.delete': '删除',
      'unit.enable': '开启开机自启',
      'unit.disable': '关闭开机自启',
      'boot.start': '开机拉起',
      'discovered.adopt': '纳管',
      'discovered.ignore': '忽略',
      'discovered.unignore': '取消忽略',
    }
    for (const [action, label] of Object.entries(want))
      expect(jobActionLabel(action, t, te), action).toBe(label)
  })
  it('falls back to the raw name only for an action it does not know', () => {
    expect(jobActionLabel('future.thing', t, te)).toBe('future.thing')
  })
})

describe('capabilityNoteText', () => {
  it('names the account the system does not allow to control a system unit', () => {
    const n = { capability: 'stop', code: 'system_scope_not_permitted', params: { user: 'alice' } }
    expect(capabilityNoteText(n, t, te)).toBe('面板以 alice 运行，系统不允许它操作这个服务')
  })
})
