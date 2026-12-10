// @vitest-environment happy-dom
//
// The systemd source card (SPEC-0005 3.1): scope, unit file, ExecStart,
// Restart=, NRestarts and UnitFileState; a system unit the system does
// not allow the panel to change offers no change of its enablement.
import { NMessageProvider } from 'naive-ui'
import { createPinia } from 'pinia'
import { describe, expect, it } from 'vitest'
import { createApp, h, nextTick } from 'vue'

import type { UnitView } from '@/api/types'
import { i18n } from '@/i18n'

import { panelFor } from './index'
import SystemdPanel from './SystemdPanel.vue'

function view(scope: 'user' | 'system', extra: Partial<UnitView['status']> = {}): UnitView {
  const system = scope === 'system'
  return {
    id: `local/systemd/${system ? 'cron' : 'notes'}`,
    unit: {
      metadata: { name: system ? 'cron' : 'notes' },
      spec: {
        provider: 'systemd',
        enabled: true,
        systemd: { scope, unit: system ? 'cron.service' : 'notes.service' },
      },
    },
    status: {
      phase: 'running',
      health: 'disabled',
      intent: 'running',
      sync: 'ok',
      restarts: 3,
      observed_at: '2026-01-01T00:00:00Z',
      started_at: new Date(Date.now() - 7200_000).toISOString(),
      boot_setting: {
        kind: 'unit_file_state',
        value: 'enabled',
        enabled: true,
        on_value: 'enabled',
        off_value: 'disabled',
      },
      attributes: {
        scope,
        unit: system ? 'cron.service' : 'notes.service',
        fragment_path: system
          ? '/lib/systemd/system/cron.service'
          : '/home/me/.config/systemd/user/notes.service',
        exec_start: '/usr/bin/notes-sync --interval=60',
        restart: 'always',
        n_restarts: '3',
        unit_file_state: 'enabled',
        state: 'active (running)',
      },
      capability_notes: system
        ? (['start', 'stop', 'restart', 'set_boot'] as const).map((c) => ({
            capability: c,
            code: 'system_scope_not_permitted',
            params: { user: 'alice' },
          }))
        : undefined,
      ...extra,
    },
    capabilities: system
      ? ['logs', 'stats', 'edit', 'delete']
      : ['start', 'stop', 'restart', 'logs', 'stats', 'set_boot', 'edit', 'delete'],
    auto_repair: false,
    delete_stops: false,
  } as UnitView
}

async function mount(unit: UnitView) {
  const el = document.createElement('div')
  document.body.append(el)
  createApp({ render: () => h(NMessageProvider, () => h(SystemdPanel, { unit })) })
    .use(createPinia())
    .use(i18n)
    .mount(el)
  await nextTick()
  return el
}

const fact = (el: HTMLElement, key: string) => el.querySelector(`[data-attr="${key}"]`)?.textContent?.trim()

describe('SystemdPanel', () => {
  it('is the systemd provider panel', () => {
    expect(panelFor('systemd')).toBe(SystemdPanel)
  })

  it('shows the unit facts of a user unit', async () => {
    const el = await mount(view('user'))
    expect(fact(el, 'scope')).toBe('用户级')
    expect(fact(el, 'fragment_path')).toBe('/home/me/.config/systemd/user/notes.service')
    expect(fact(el, 'exec_start')).toBe('/usr/bin/notes-sync --interval=60')
    expect(fact(el, 'restart')).toBe('always')
    expect(fact(el, 'n_restarts')).toBe('3')
    expect(fact(el, 'unit_file_state')).toBe('enabled')
    expect(fact(el, 'uptime')).toContain('2 小时')
    expect(el.querySelector('[data-unregister-note]')!.textContent).toContain('不会修改单元文件')
  })

  it('offers both resolutions of a boot mismatch on a user unit', async () => {
    const v = view('user', { boot_mismatch: true })
    v.status.boot_setting = {
      kind: 'unit_file_state',
      value: 'disabled',
      enabled: false,
      on_value: 'enabled',
      off_value: 'disabled',
    }
    const el = await mount(v)
    expect(el.querySelector('[data-boot-mismatch]')!.textContent).toContain('单元的启用状态：disabled')
    expect(el.querySelector('[data-boot-push]')).not.toBeNull()
    expect(el.querySelector('[data-boot-pull]')).not.toBeNull()
  })

  it('offers no change the system does not allow on a system unit', async () => {
    const el = await mount(view('system', { boot_mismatch: true }))
    expect(fact(el, 'scope')).toBe('系统级')
    expect(el.querySelector('[data-boot-mismatch]')).toBeNull()
    expect(el.querySelector('[data-boot-push]')).toBeNull()
  })
})
