// @vitest-environment happy-dom
//
// What a start or stop plan reaches beyond the unit (SPEC-0005 3.2): the
// units added because of dependencies, and the warnings, in Chinese.
import { describe, expect, it } from 'vitest'
import { createApp, h, nextTick } from 'vue'

import type { Job } from '@/api/types'
import { i18n } from '@/i18n'

import PlanNotes from './PlanNotes.vue'

function job(): Job {
  return {
    id: 'j',
    action: 'unit.start',
    targets: ['local/process/api', 'local/docker/db'],
    principal: { kind: 'user', id: 'u' },
    state: 'planned',
    created_at: '2026-01-01T00:00:00Z',
    plan: {
      risk: 'R2',
      requires_approval: false,
      layers: [
        [{ unit: 'local/docker/db', action: 'unit.start', added: 'dependency' }],
        [{ unit: 'local/process/api', action: 'unit.start' }],
      ],
      warnings: [
        { code: 'dependency_not_startable', unit: 'cron', for: 'db', message: 'x' },
        { code: 'dependency_missing', unit: 'ghost', for: 'api', message: 'x' },
      ],
    },
  } as Job
}

async function mount(j: Job | null) {
  const el = document.createElement('div')
  document.body.append(el)
  createApp({ render: () => h(PlanNotes, { job: j }) })
    .use(i18n)
    .mount(el)
  await nextTick()
  return el
}

describe('PlanNotes', () => {
  it('lists the added units and localised warnings', async () => {
    const el = await mount(job())
    expect(el.querySelector('[data-plan-added]')!.textContent).toContain('因依赖加入，将先启动：db')
    const w = [...el.querySelectorAll('[data-plan-warning]')].map((x) => x.textContent!.trim())
    expect(w).toEqual(['依赖 cron 未在运行，面板不能启动它（db 需要它）', 'api 依赖的 ghost 不存在'])
  })
  it('renders nothing for a plan that stays within its targets', async () => {
    const el = await mount(null)
    expect(el.querySelector('[data-plan-notes]')).toBeNull()
  })
})
