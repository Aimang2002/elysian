// @vitest-environment happy-dom
//
// ACCESS · 接入通道 (ADR-0013, SPEC-0005 3.4): the access path units get
// their own board at the top of the overview, with a lock mark, a restart as
// the main action, and the close actions exactly as the server allows them
// — the board never decides the deployment's level itself.
import { createPinia } from 'pinia'
import { describe, expect, it } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createRouter, createMemoryHistory } from 'vue-router'

import type { UnitView } from '@/api/types'
import { i18n } from '@/i18n'

import AccessBoard from './AccessBoard.vue'

function accessUnit(level: 'locked' | 'confirm' | 'off', closable: boolean): UnitView {
  return {
    id: 'local/systemd/frpc',
    unit: {
      metadata: { name: 'frpc', title: '隧道' },
      spec: { provider: 'systemd', enabled: true, protected: true, access_path: true },
    },
    status: {
      phase: 'running',
      health: 'disabled',
      intent: 'running',
      sync: 'ok',
      restarts: 0,
      observed_at: '2026-01-01T00:00:00Z',
    },
    capabilities: ['start', 'stop', 'restart', 'logs', 'set_boot'],
    auto_repair: false,
    access: {
      path: true,
      level,
      closable,
      ...(closable
        ? {}
        : {
            close_blocked_reason: level === 'locked' ? 'access_path_locked' : 'access_path_needs_permission',
          }),
    },
  } as UnitView
}

async function mount(unit: UnitView) {
  const el = document.createElement('div')
  document.body.append(el)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/units/:node/:provider/:name', name: 'unit', component: { render: () => null } }],
  })
  await router.push('/')
  createApp({ render: () => h(AccessBoard, { units: [unit], sparks: {} }) })
    .use(i18n)
    .use(createPinia())
    .use(router)
    .mount(el)
  await nextTick()
  return el
}

describe('AccessBoard', () => {
  it('shows the access path unit in its own board, with the level and a restart', async () => {
    const el = await mount(accessUnit('confirm', true))
    const board = el.querySelector('[data-access-board]')!
    expect(board.getAttribute('data-access-level')).toBe('confirm')
    expect(board.querySelector('[data-access-lock]')).not.toBeNull()
    expect(board.querySelector('[data-access-unit]')!.textContent).toContain('隧道')
    expect(board.querySelector('[data-access-restart]')!.textContent!.trim()).toBe('重启')
    expect(board.querySelector('[data-access-blocked]')).toBeNull()
  })

  it('says the deployment locked it instead of offering close actions', async () => {
    const el = await mount(accessUnit('locked', false))
    const note = el.querySelector('[data-access-blocked]')!
    expect(note.textContent).toContain('已由部署者锁定')
    // The row note gives the way out; there is no separate footer.
    expect(el.querySelector('[data-access-foot]')).toBeNull()
    // The restart stays available at every level.
    expect(el.querySelector('[data-access-restart]')).not.toBeNull()
  })

  it('explains a token without access_path:close', async () => {
    const el = await mount(accessUnit('confirm', false))
    expect(el.querySelector('[data-access-blocked]')!.textContent).toContain('access_path:close')
  })
})
