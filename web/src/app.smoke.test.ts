// @vitest-environment happy-dom
//
// Smoke test of the real app shell: real router, stores, i18n and Naive
// UI, with only fetch and EventSource stubbed. It fails on any error
// during startup and checks the behaviours that broke in a real browser
// (stream never opening, navigation highlight, start-all button, boot
// line, dark theme).
import { createPinia } from 'pinia'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App as VueApp } from 'vue'

import type { UnitView } from '@/api/types'
import { FakeEventSource, jsonResponse } from '@/test/fakes'
import fixture from '@/test/fixtures/schemas.json'

function unit(name: string, sync: UnitView['status']['sync'], phase: UnitView['status']['phase']): UnitView {
  return {
    id: `local/process/${name}`,
    unit: { metadata: { name, group: 'demo' }, spec: { provider: 'process', enabled: true } },
    status: {
      phase,
      health: 'disabled',
      intent: 'running',
      sync,
      restarts: 0,
      observed_at: '2026-01-01T00:00:00Z',
    },
    capabilities: ['start', 'stop', 'restart', 'logs', 'edit', 'delete'],
    auto_repair: false,
  }
}

const units = [unit('down', 'drifted', 'stopped'), unit('web', 'ok', 'running')]
units[1]!.unit.spec.protected = true

// Docker units (served by their own routes; not in the main list so the
// earlier tests keep their counts).
function dockerUnit(name: string, extra: Partial<UnitView['status']>, enabled: boolean): UnitView {
  return {
    id: `local/docker/${name}`,
    unit: {
      metadata: { name, group: 'containers' },
      spec: { provider: 'docker', enabled, docker: { container: name } },
    },
    status: {
      phase: 'running',
      health: 'disabled',
      intent: 'running',
      sync: 'ok',
      restarts: 0,
      observed_at: '2026-01-01T00:00:00Z',
      ...extra,
    },
    capabilities: ['start', 'stop', 'restart', 'stats', 'set_boot', 'edit', 'delete'],
    auto_repair: false,
    delete_stops: false,
  } as UnitView
}
const dockerUnits = [
  dockerUnit(
    'box',
    {
      boot_setting: {
        kind: 'restart_policy',
        value: 'no',
        enabled: false,
        on_value: 'unless-stopped',
        off_value: 'no',
      },
      boot_mismatch: true,
      attributes: {
        image: 'nginx:alpine',
        container_id: 'abcdef123456',
        restart_policy: 'no',
        ports: '0.0.0.0:8080→80/tcp',
        log_driver: 'none',
      },
      capability_notes: [{ capability: 'logs', code: 'log_driver_unsupported', params: { driver: 'none' } }],
      started_at: new Date(Date.now() - 3600_000).toISOString(),
    },
    true,
  ),
  dockerUnit(
    'web2',
    {
      boot_setting: {
        kind: 'restart_policy',
        value: 'unless-stopped',
        enabled: true,
        on_value: 'unless-stopped',
        off_value: 'no',
      },
    },
    true,
  ),
  dockerUnit(
    'gone',
    {
      phase: 'unknown',
      sync: 'drifted',
      drift: 'should_run',
      reason_code: 'container_missing',
      reason_params: { container: 'gone' },
      message: 'container gone does not exist',
    },
    true,
  ),
  dockerUnit('worker', { phase: 'running', sync: 'drifted', drift: 'should_stop', intent: 'stopped' }, false),
  dockerUnit(
    'crashy',
    { phase: 'running', sync: 'ok', flapping: true, recent_restarts: 4, restart_window_seconds: 600 },
    true,
  ),
]
// A process unit whose start failed (served with the docker units).
const broken = unit('broken', 'drifted', 'failed')
broken.capabilities = ['start', 'stop', 'restart', 'edit', 'delete']
broken.status = {
  ...broken.status,
  drift: 'should_run',
  reason_code: 'start_failed',
  reason_params: {
    cause: 'executable_missing',
    path: '/srv/does-not-exist',
    detail: 'executable /srv/does-not-exist: stat /srv/does-not-exist: no such file or directory',
  },
  message: 'executable /srv/does-not-exist: stat /srv/does-not-exist: no such file or directory',
}
dockerUnits.push(broken)
const brokenEvents = [
  {
    id: 3,
    type: 'unit.phase_changed',
    version: 1,
    time: '2026-01-01T00:00:03Z',
    unit: broken.id,
    data: { from: 'unknown', to: 'unknown', restarts: 0 },
  },
  {
    id: 2,
    type: 'unit.status_changed',
    version: 1,
    time: '2026-01-01T00:00:02Z',
    unit: broken.id,
    data: { reason_code: 'start_failed', boot_mismatch: false },
  },
  {
    id: 1,
    type: 'unit.phase_changed',
    version: 1,
    time: '2026-01-01T00:00:01Z',
    unit: broken.id,
    data: { from: 'stopped', to: 'failed', restarts: 0 },
  },
]
let listDocker = false

// The inbox of unmanaged containers.
const inboxItem = (name: string, phase: string, policy: string, image: string, enabled: boolean) => ({
  provider: 'docker',
  name,
  ref: { container: name },
  phase,
  suggested: { enabled, docker: { container: name } },
  suggested_name: name.toLowerCase(),
  attributes: { image, state: phase === 'running' ? 'running' : 'exited', restart_policy: policy, ports: '' },
})
const inbox = {
  items: [
    inboxItem('Inbox-Backup', 'exited', 'no', 'fake/backup:2', false),
    inboxItem('inbox-cache', 'running', 'unless-stopped', 'redis:7-alpine', true),
  ],
  providers: [{ provider: 'docker', available: true, count: 2 }] as Array<Record<string, unknown>>,
  count: 2,
  ignored: [
    {
      provider: 'docker',
      name: 'old-thing',
      ignored_at: '2026-11-20T10:00:00Z',
      ignored_by: 'user:u1',
      present: false,
    },
  ],
}
const objectJob = (state: string) => ({
  id: 'ja',
  action: 'discovered.adopt',
  targets: state === 'failed' ? ['local/docker/inbox-backup'] : [],
  objects: [
    { provider: 'docker', name: 'Inbox-Backup' },
    { provider: 'docker', name: 'inbox-cache' },
  ],
  principal: { kind: 'user', id: 'u1', name: 'admin' },
  state,
  created_at: new Date().toISOString(),
  ...(state === 'failed' ? { summary: { succeeded: 1, failed: 1, skipped: 0 } } : {}),
  steps: [
    {
      object: { provider: 'docker', name: 'Inbox-Backup' },
      action: 'discovered.adopt',
      layer: 0,
      state: state === 'failed' ? 'succeeded' : 'pending',
    },
    {
      object: { provider: 'docker', name: 'inbox-cache' },
      action: 'discovered.adopt',
      layer: 0,
      state: state === 'failed' ? 'failed' : 'pending',
      ...(state === 'failed'
        ? {
            error: 'a unit named "inbox-cache" exists',
            error_code: 'duplicate',
            error_params: { value: 'inbox-cache' },
          }
        : {}),
    },
  ],
})
// The "down" unit carries a field no form knows (it must survive edits);
// "web" runs with an older config and has links.
units[0]!.unit.spec = {
  ...units[0]!.unit.spec,
  notify: { channel: 'qq' },
  process: { command: ['/bin/true'] },
} as UnitView['unit']['spec']
units[1]!.status.restart_required = true
units[1]!.unit.spec.links = [{ title: 'Web UI', url: 'http://127.0.0.1:8080/' }]
const job = (state: string, extra: Record<string, unknown> = {}) => ({
  id: 'j1',
  action: 'unit.apply',
  targets: ['local/process/newsvc'],
  principal: { kind: 'user', id: 'u1', name: 'admin' },
  state,
  created_at: new Date().toISOString(),
  ...extra,
})
const specProblems = [
  { file: 'broken.yaml', errors: [{ file: 'broken.yaml', line: 3, field: 'metadata', message: 'bad' }] },
]
const requests: { method: string; url: string; body?: string }[] = []

// Boot sessions in the three shapes the overview distinguishes.
const hourAgo = () => new Date(Date.now() - 3600_000).toISOString()
const boots = {
  quiet: () => ({
    id: 'b0',
    started_at: hourAgo(),
    detected_at: hourAgo(),
    settled_at: hourAgo(),
    summary: { total: 0, ready: 0, not_ready: 0, duration_seconds: 1 },
    units: [],
  }),
  progress: () => ({
    id: 'b1',
    started_at: hourAgo(),
    detected_at: hourAgo(),
    progress: { ready: 1, total: 2 },
    units: [],
  }),
  bad: () => ({
    id: 'b1',
    started_at: hourAgo(),
    detected_at: hourAgo(),
    settled_at: new Date().toISOString(),
    summary: { total: 4, ready: 2, not_ready: 2, duration_seconds: 75 },
    job_ids: ['jb'],
    units: [
      { unit: 'local/process/web', outcome: 'ready', started_at: hourAgo(), ready_at: hourAgo() },
      {
        unit: 'local/process/down',
        outcome: 'failed',
        started_at: hourAgo(),
        reason_code: 'start_failed',
        reason_params: {
          cause: 'not_executable',
          path: '/srv/app/run.sh',
          detail: '/srv/app/run.sh is not an executable file',
        },
      },
      {
        unit: 'local/process/demo-was-up',
        outcome: 'ready',
        ready_at: hourAgo(),
        skip_code: 'already_running',
      },
      {
        unit: 'local/process/model',
        outcome: 'failed',
        started_at: hourAgo(),
        reason_code: 'still_starting',
        reason_params: { health: 'starting' },
      },
    ],
  }),
  ok: () => ({
    id: 'b1',
    started_at: hourAgo(),
    detected_at: hourAgo(),
    settled_at: new Date().toISOString(),
    summary: { total: 2, ready: 2, not_ready: 0, duration_seconds: 75 },
    units: [],
  }),
}
let overviewBoot: () => Record<string, unknown> = boots.quiet
let devMode = true
const batchSteps = (dry: boolean, action: string) => {
  if (action === 'stop')
    return [
      { unit: 'local/process/web', action: 'unit.stop', layer: 0, state: 'pending' },
      {
        unit: 'local/process/down',
        action: 'unit.stop',
        layer: 0,
        state: 'skipped',
        skip_code: 'already_stopped',
      },
    ]
  return [
    {
      unit: 'local/process/down',
      action: 'unit.start',
      layer: 0,
      state: dry ? 'pending' : 'failed',
      ...(dry ? {} : { error: 'spawn failed' }),
    },
    {
      unit: 'local/process/web',
      action: 'unit.start',
      layer: 1,
      state: 'skipped',
      skip_code: dry ? 'already_running' : 'dependency_failed',
      skip_params: dry ? undefined : { unit: 'down' },
    },
  ]
}
const batchJob = () =>
  job('failed', {
    id: 'jb',
    action: 'unit.start',
    targets: ['local/process/down', 'local/process/web'],
    steps: batchSteps(false, 'start'),
    summary: { succeeded: 0, failed: 1, skipped: 1 },
  })
const groupList = [
  {
    name: 'bot',
    defined: true,
    title: '机器人',
    order: 10,
    counts: { total: 0, ok: 0, converging: 0, drifted: 0, held: 0 },
    units: [],
  },
  {
    name: 'web',
    defined: true,
    title: '网站',
    order: 20,
    counts: { total: 0, ok: 0, converging: 0, drifted: 0, held: 0 },
    units: [],
  },
  {
    name: 'demo',
    defined: false,
    counts: { total: 2, ok: 1, converging: 0, drifted: 1, held: 0 },
    units: [],
  },
]

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = String(input)
  const method = init?.method ?? 'GET'
  requests.push({ method, url, body: typeof init?.body === 'string' ? init.body : undefined })
  const path = url.replace(/^https?:\/\/[^/]+/, '').split('?')[0]
  if (path === '/api/v1/auth/me')
    return jsonResponse(200, {
      principal: { kind: 'user', id: 'u1', name: 'admin', role: 'admin' },
      csrf_token: 'c',
    })
  const dry = url.includes('dry_run=true')
  if (path === '/api/v1/schemas/unit') return jsonResponse(200, { schema: fixture.unit_schema })
  if (path === '/api/v1/providers') return jsonResponse(200, { items: fixture.providers })
  if (path === '/api/v1/discovered') return jsonResponse(200, inbox)
  if (path === '/api/v1/discovered/docker/Inbox-Backup/adopt') {
    const body = JSON.parse(String(init?.body ?? '{}')) as { name?: string }
    if (body.name === 'inbox-backup')
      return jsonResponse(422, {
        error: {
          code: 'validation_failed',
          message: 'validation failed: metadata.name: a unit named "inbox-backup" exists',
          details: {
            fields: [
              {
                field: 'metadata.name',
                code: 'duplicate',
                params: { value: 'inbox-backup' },
                message: 'a unit named "inbox-backup" exists',
              },
            ],
          },
        },
      })
    return jsonResponse(202, job('queued'))
  }
  if (path === '/api/v1/discovered/adopt') return jsonResponse(202, objectJob('running'))
  if (path === '/api/v1/jobs/ja') return jsonResponse(200, objectJob('failed'))
  if (path?.startsWith('/api/v1/discovered/') && method === 'POST')
    return jsonResponse(
      202,
      job('queued', { action: path.endsWith('/unignore') ? 'discovered.unignore' : 'discovered.ignore' }),
    )
  if (path === '/api/v1/units' && method === 'POST') {
    const body = JSON.parse(String(init?.body ?? '{}')) as { metadata?: { name?: string } }
    if (body.metadata?.name === 'bad')
      return jsonResponse(422, {
        error: {
          code: 'validation_failed',
          message: 'invalid',
          details: {
            fields: [
              {
                field: 'metadata.name',
                code: 'invalid_name',
                params: { value: 'bad' },
                message: 'invalid unit name',
              },
            ],
          },
        },
      })
    if (dry)
      return jsonResponse(
        202,
        job('planned', {
          preflight: {
            warnings: [
              {
                code: 'executable_missing',
                field: 'spec.process.command.0',
                message: 'x',
                params: { path: '/path/to/program' },
              },
            ],
            effects: [{ code: 'create_stopped', message: 'x' }],
          },
        }),
      )
    return jsonResponse(202, job('queued'))
  }
  if (path === '/api/v1/units')
    return jsonResponse(200, { items: listDocker ? [...units, ...dockerUnits] : units })
  if (path === `/api/v1/units/${broken.id}/events`) return jsonResponse(200, { items: brokenEvents })
  if (path?.startsWith('/api/v1/units/') && path.endsWith('/events')) return jsonResponse(200, { items: [] })
  if (path?.startsWith('/api/v1/units/local/docker/') && method === 'DELETE')
    return jsonResponse(202, job('queued', { action: 'unit.delete' }))
  const du = dockerUnits.find((u) => path === `/api/v1/units/${u.id}`)
  if (du) return jsonResponse(200, du)
  if (path === '/api/v1/units/local/process/down' && method === 'PUT') {
    const body = JSON.parse(String(init?.body ?? '{}')) as { spec?: { process?: Record<string, unknown> } }
    if (body.spec?.process?.comand)
      return jsonResponse(422, {
        error: {
          code: 'validation_failed',
          message: 'validation failed: spec.process.comand: unknown field (did you mean "command"?)',
          details: {
            fields: [
              {
                field: 'spec.process.comand',
                code: 'unknown_field',
                params: { suggestion: 'command' },
                suggestion: 'command',
                message: 'unknown field (did you mean "command"?)',
              },
              {
                field: 'spec.process.logs.keep',
                code: 'range',
                params: { min: '0', max: '100' },
                message: 'must be between 0 and 100',
              },
            ],
          },
        },
      })
    return jsonResponse(
      202,
      dry
        ? job('planned', {
            preflight: { warnings: [], effects: [{ code: 'restart_required', message: 'x' }] },
          })
        : job('queued'),
    )
  }
  if (path?.startsWith('/api/v1/units/') && path.includes('/actions/'))
    return jsonResponse(202, job('queued', { action: 'unit.stop' }))
  if (path === '/api/v1/units/local/process/web') return jsonResponse(200, units[1])
  if (path?.startsWith('/api/v1/units/')) return jsonResponse(200, units[0])
  if (path === '/api/v1/jobs/jb') return jsonResponse(200, batchJob())
  if (path === '/api/v1/groups') return jsonResponse(200, { items: groupList })
  if (path?.startsWith('/api/v1/groups/') && method === 'PUT')
    return jsonResponse(200, {
      apiVersion: 'ops/v1',
      kind: 'Group',
      ...JSON.parse(String(init?.body ?? '{}')),
    })
  if (path?.startsWith('/api/v1/groups/') && method === 'DELETE') return new Response(null, { status: 204 })
  if (path === '/api/v1/boots') return jsonResponse(200, { items: [boots.bad()] })
  if (path === '/api/v1/boots/b1') return jsonResponse(200, boots.bad())
  if (path === '/api/v1/dev/simulate-boot') return jsonResponse(202, boots.progress())
  if (path === '/api/v1/jobs/j1')
    return jsonResponse(
      200,
      job('running', {
        steps: [
          { unit: 'local/process/a', action: 'unit.start', layer: 0, state: 'succeeded' },
          { unit: 'local/process/b', action: 'unit.start', layer: 1, state: 'running' },
        ],
      }),
    )
  if (path === '/api/v1/overview')
    return jsonResponse(200, {
      counts: { total: 2, ok: 1, converging: 0, drifted: 1, held: 0 },
      groups: [
        {
          name: 'demo',
          defined: true,
          title: '演示',
          order: 10,
          counts: { total: 2, ok: 1, converging: 0, drifted: 1, held: 0 },
          units: [],
        },
      ],
      spec_problems: specProblems,
      dev_mode: devMode,
      boot: overviewBoot(),
    })
  if (path === '/api/v1/actions/batch') {
    const body = JSON.parse(String(init?.body ?? '{}')) as { action: string; dry_run?: boolean }
    if (body.dry_run)
      return jsonResponse(
        202,
        job('planned', {
          id: 'jp',
          action: `unit.${body.action}`,
          steps: batchSteps(true, body.action),
          plan: {
            layers: [],
            risk: 'R2',
            requires_approval: false,
            confirm_required: body.action === 'start' ? [] : ['web'],
          },
        }),
      )
    return jsonResponse(202, { ...batchJob(), state: 'queued', summary: undefined })
  }
  if (path === '/api/v1/jobs')
    return jsonResponse(200, {
      items: [
        job('succeeded', {
          id: 'j2',
          action: 'unit.start',
          principal: { kind: 'system', id: 'reconciler', name: 'reconciler' },
          reason: 'auto-repair: intent is running but the unit is stopped',
          reason_code: 'auto_repair',
        }),
      ],
    })
  if (path?.endsWith('/events')) return jsonResponse(200, { items: [] })
  return jsonResponse(404, { error: { code: 'not_found', message: path } })
}

const errors: unknown[] = []
let app: VueApp
let root: HTMLElement

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) {
    await new Promise((r) => setTimeout(r, 10))
    await nextTick()
  }
}

beforeAll(async () => {
  vi.stubGlobal('EventSource', FakeEventSource)
  vi.stubGlobal('fetch', vi.fn(fakeFetch))
  vi.spyOn(console, 'error').mockImplementation((...args: unknown[]) => errors.push(args))
  window.addEventListener('error', (e) => errors.push(e.error ?? e.message))
  window.addEventListener('unhandledrejection', (e) => errors.push(e.reason))

  const { default: App } = await import('@/App.vue')
  const { router } = await import('@/router')
  const { i18n } = await import('@/i18n')
  root = document.createElement('div')
  document.body.append(root)
  app = createApp(App).use(createPinia()).use(router).use(i18n)
  app.config.errorHandler = (err) => errors.push(err)
  await router.push('/')
  app.mount(root)
  await router.isReady()
  await settle()
})

afterAll(() => {
  app?.unmount()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function typeInto(input: HTMLInputElement, value: string): void {
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function clickMode(mode: string): void {
  root.querySelector<HTMLInputElement>(`[data-mode="${mode}"] input`)!.click()
}

function modeChecked(): string[] {
  return [...root.querySelectorAll<HTMLElement>('[data-mode]')]
    .filter((e) => e.classList.contains('n-radio-button--checked'))
    .map((e) => e.dataset.mode!)
}

function navActive(): string[] {
  return [...root.querySelectorAll('[data-nav].active')].map((el) => el.getAttribute('data-nav') ?? '')
}

describe('app shell', () => {
  it('starts without errors and opens the event stream', async () => {
    expect(errors).toEqual([])
    const src = FakeEventSource.instances.find((s) => s.url.startsWith('/api/v1/events/stream'))
    expect(src).toBeDefined()
    src!.open()
    await settle()
    expect(root.textContent).toContain('实时')
  })

  it('clears the spec problems banner when the problem set becomes empty', async () => {
    expect(root.textContent).toContain('个配置文件无法加载')
    const src = FakeEventSource.instances.find((s) => s.url.startsWith('/api/v1/events/stream'))!
    src.emit('spec.problems_changed', {
      id: 50,
      type: 'spec.problems_changed',
      version: 1,
      time: new Date().toISOString(),
      data: { problems: [], count: 0 },
    })
    await settle()
    expect(root.textContent).not.toContain('个配置文件无法加载')
  })

  it('shows the overview with the start-all button and an honest boot line', async () => {
    expect(root.textContent).toContain('应开未开')
    expect(root.querySelector('[data-start-all]')).not.toBeNull()
    expect(root.querySelector('[data-boot-kind]')?.getAttribute('data-boot-kind')).toBe('quiet')
    expect(root.textContent).toContain('已运行')
    expect(root.textContent).not.toContain('个就绪')
  })

  it('previews start-all from the server plan, then shows progress and a summary', async () => {
    root.querySelector<HTMLButtonElement>('[data-start-all]')!.click()
    await settle()
    const dry = requests.filter((r) => r.url.startsWith('/api/v1/actions/batch'))
    expect(dry).toHaveLength(1)
    expect(JSON.parse(dry[0]!.body!)).toMatchObject({
      action: 'start',
      dry_run: true,
      targets: { ids: ['local/process/down'] },
    })
    const dialog = document.querySelector('[data-batch-dialog]')!
    expect(dialog.getAttribute('data-batch-phase')).toBe('preview')
    expect(dialog.querySelector('[data-batch-step="local/process/down"]')!.textContent).toContain('将执行')
    expect(dialog.querySelector('[data-batch-step="local/process/web"]')!.textContent).toContain('已在运行')
    expect(dialog.querySelectorAll('[data-layer]')).toHaveLength(2)
    document.querySelector<HTMLButtonElement>('[data-batch-run]')!.click()
    await settle()
    const run = requests.filter((r) => r.url.startsWith('/api/v1/actions/batch'))[1]!
    expect(JSON.parse(run.body!).dry_run).toBeUndefined()
    const done = document.querySelector('[data-batch-dialog]')!
    expect(done.getAttribute('data-batch-phase')).toBe('done')
    expect(done.querySelector('[data-batch-summary]')!.textContent).toContain(
      '成功 0 个，失败 1 个，跳过 1 个',
    )
    expect(done.querySelector('[data-batch-step="local/process/web"]')!.textContent).toContain(
      '依赖的 down 未成功',
    )
    expect(done.querySelector('[data-batch-job-link]')!.getAttribute('href')).toBe('/jobs/jb')
    document.querySelector<HTMLElement>('.n-card-header__close')?.click()
    await settle()
  })

  it('shows group cards in server order, collapsible without hiding problems, with group actions', async () => {
    const card = root.querySelector('[data-group-card="demo"]')!
    expect(card.textContent).toContain('演示')
    expect(card.querySelector('[data-group-abnormal="demo"]')!.textContent).toContain('1 个异常')
    root.querySelector<HTMLButtonElement>('[data-group-toggle="demo"]')!.click()
    await settle()
    const collapsed = root.querySelector('[data-group-card="demo"]')!
    expect(collapsed.querySelector('.chips')).toBeNull()
    expect(collapsed.querySelector('[data-group-abnormal="demo"]')).not.toBeNull()
    expect(localStorage.getItem('ops.collapsedGroups')).toBe('["demo"]')
    root.querySelector<HTMLButtonElement>('[data-group-toggle="demo"]')!.click()
    await settle()
    const before = requests.length
    root.querySelector<HTMLButtonElement>('[data-group-action="stop:demo"]')!.click()
    await settle()
    const dialog = document.querySelector('[data-batch-dialog]')!
    expect(dialog.querySelector('[data-batch-protected]')).not.toBeNull()
    const run = document.querySelector<HTMLButtonElement>('[data-batch-run]')!
    expect(run.disabled).toBe(true)
    typeInto(dialog.querySelector<HTMLInputElement>('[data-confirm-input="web"] input')!, 'web')
    await settle()
    expect(document.querySelector<HTMLButtonElement>('[data-batch-run]')!.disabled).toBe(false)
    document.querySelector<HTMLButtonElement>('[data-batch-run]')!.click()
    await settle()
    const posted = requests.slice(before).filter((r) => r.url.startsWith('/api/v1/actions/batch'))
    expect(JSON.parse(posted[0]!.body!)).toMatchObject({
      action: 'stop',
      dry_run: true,
      targets: { group: 'demo' },
    })
    expect(JSON.parse(posted[1]!.body!)).toMatchObject({
      action: 'stop',
      targets: { group: 'demo' },
      confirm: 'web',
    })
    document.querySelector<HTMLElement>('.n-card-header__close')?.click()
    await settle()
  })

  it('shows the boot summary in its three forms and offers a simulated boot in dev mode', async () => {
    const src = FakeEventSource.instances.find((s) => s.url.startsWith('/api/v1/events/stream'))!
    const kick = async (shape: () => Record<string, unknown>) => {
      overviewBoot = shape
      src.emit('boot.updated', {
        id: 90,
        type: 'boot.updated',
        version: 1,
        time: new Date().toISOString(),
        data: { boot_id: 'b1' },
      })
      await new Promise((r) => setTimeout(r, 200))
      await settle()
      return root.querySelector('[data-boot-summary]')!
    }
    let line = await kick(boots.progress)
    expect(line.getAttribute('data-boot-kind')).toBe('progress')
    expect(line.textContent).toContain('开机中：已就绪 1 / 共 2')
    line = await kick(boots.ok)
    expect(line.getAttribute('data-boot-kind')).toBe('ok')
    expect(line.textContent).toContain('开机后 2 个服务全部就绪，用时')
    line = await kick(boots.bad)
    expect(line.getAttribute('data-boot-kind')).toBe('bad')
    expect(line.textContent).toContain('开机后有 2 个服务未就绪')
    expect(line.querySelector('a')!.getAttribute('href')).toBe('/boots/b1')
    root.querySelector<HTMLButtonElement>('[data-simulate-boot]')!.click()
    await settle()
    expect(document.querySelector('[data-simulate-dialog]')!.textContent).toContain(
      '先停止所有正在运行的服务',
    )
    document.querySelector<HTMLButtonElement>('[data-simulate-confirm]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url === '/api/v1/dev/simulate-boot')).toBe(true)
  })

  it('never renders the simulated-boot control when the server is not in dev mode', async () => {
    devMode = false
    const src = FakeEventSource.instances.find((s) => s.url.startsWith('/api/v1/events/stream'))!
    src.emit('boot.updated', {
      id: 91,
      type: 'boot.updated',
      version: 1,
      time: new Date().toISOString(),
      data: { boot_id: 'b1' },
    })
    await new Promise((r) => setTimeout(r, 200))
    await settle()
    expect(root.querySelector('[data-boot-summary]')).not.toBeNull()
    expect(root.querySelector('[data-simulate-boot]')).toBeNull()
    expect(document.querySelector('[data-simulate-dialog]')).toBeNull()
  })

  it('highlights exactly the navigation entry of the current page', async () => {
    const { router } = await import('@/router')
    expect(navActive()).toEqual(['overview'])
    for (const [path, want] of [
      ['/units', 'units'],
      ['/units/local/process/down', 'units'],
      ['/jobs', 'jobs'],
      ['/boots', 'boots'],
      ['/boots/b1', 'boots'],
      ['/settings', 'settings'],
      ['/', 'overview'],
    ] as const) {
      await router.push(path)
      await settle()
      expect(navActive(), path).toEqual([want])
    }
  })

  it('applies the dark theme to the document', async () => {
    const { usePreferencesStore } = await import('@/stores/preferences')
    const prefs = usePreferencesStore()
    prefs.theme = 'dark'
    await settle()
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    prefs.theme = 'light'
    await settle()
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })

  it('reported no errors during the whole run', () => {
    expect(errors).toEqual([])
  })

  it('creates a unit from a template with a preflight', async () => {
    const { router } = await import('@/router')
    await router.push('/units/new')
    await settle()
    expect(root.querySelectorAll('[data-template]')).toHaveLength(3)
    root.querySelector<HTMLElement>('[data-template="executable"]')!.click()
    await settle()
    // Templates give examples as placeholders, never as values to delete.
    const arg0 = root.querySelector<HTMLInputElement>(
      '[data-field="spec.process.command"] [data-arg="0"] input',
    )!
    expect(arg0.value).toBe('')
    expect(arg0.placeholder).toBe('/home/me/app/server')
    expect(root.querySelector<HTMLInputElement>('[data-field="spec.process.cwd"] input')!.placeholder).toBe(
      '/home/me/app',
    )
    expect(
      [...root.querySelectorAll<HTMLInputElement>('input')].some((i) => i.value.includes('/path/to')),
    ).toBe(false)
    typeInto(root.querySelector<HTMLInputElement>('[data-field="metadata.name"] input')!, 'newsvc')
    await settle()
    root.querySelector<HTMLButtonElement>('[data-save]')!.click()
    await settle()
    const dialog = document.querySelector('[data-preflight]')
    expect(dialog?.textContent).toContain('保持停止状态')
    expect(dialog?.querySelector('[data-warning="executable_missing"]')).not.toBeNull()
    document.querySelector<HTMLButtonElement>('[data-confirm-save]')!.click()
    await settle()
    const post = requests.filter(
      (r) => r.method === 'POST' && r.url.startsWith('/api/v1/units') && !r.url.includes('dry_run=true'),
    )
    expect(post).toHaveLength(1)
    expect(JSON.parse(post[0]!.body!).metadata.name).toBe('newsvc')
    expect(router.currentRoute.value.name).toBe('unit')
  })

  it('shows field errors from the preflight under the field', async () => {
    const { router } = await import('@/router')
    await router.push('/units/new?fresh=1')
    await settle()
    root.querySelector<HTMLElement>('[data-template="shell-login"]')!.click()
    await settle()
    typeInto(root.querySelector<HTMLInputElement>('[data-field="metadata.name"] input')!, 'bad')
    await settle()
    root.querySelector<HTMLButtonElement>('[data-save]')!.click()
    await settle()
    const nameField = root.querySelector('[data-field="metadata.name"]')!.textContent
    expect(nameField).toContain('名称不合法：bad')
    expect(nameField).not.toContain('invalid unit name')
  })

  it('edits through YAML and keeps fields the form does not know', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/down/edit')
    await settle()
    expect(root.querySelector<HTMLInputElement>('[data-field="metadata.name"] input')!.disabled).toBe(true)
    expect([...root.querySelectorAll('[data-mode]')].map((e) => e.textContent?.trim())).toEqual([
      '表单',
      'YAML',
    ])
    expect(modeChecked()).toEqual(['form'])
    clickMode('yaml')
    await settle()
    expect(modeChecked()).toEqual(['yaml'])
    const editor = root.querySelector<HTMLTextAreaElement>('[data-yaml-editor] textarea')!
    expect(editor.value).toContain('notify')
    editor.value = editor.value.replace('/bin/true', '/bin/false')
    editor.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    clickMode('form')
    await settle()
    expect(modeChecked()).toEqual(['form'])
    expect(
      root.querySelector<HTMLInputElement>('[data-field="spec.process.command"] [data-arg="0"] input')!.value,
    ).toBe('/bin/false')
    root.querySelector<HTMLButtonElement>('[data-save]')!.click()
    await settle()
    expect(document.querySelector('[data-confirm-save-restart]')).not.toBeNull()
    document.querySelector<HTMLButtonElement>('[data-confirm-save-restart]')!.click()
    await settle()
    const put = requests.filter((r) => r.method === 'PUT' && !r.url.includes('dry_run=true'))
    expect(put).toHaveLength(1)
    expect(put[0]!.url).toContain('restart=true')
    const body = JSON.parse(put[0]!.body!)
    expect(body.spec.notify).toEqual({ channel: 'qq' })
    expect(body.spec.process.command).toEqual(['/bin/false'])
  })

  it('lists every error with path, line and localised text in YAML mode', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/down/edit?yaml=1')
    await settle()
    clickMode('yaml')
    await settle()
    const editor = root.querySelector<HTMLTextAreaElement>('[data-yaml-editor] textarea')!
    editor.value = editor.value.replace('command:', 'comand:')
    editor.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    root.querySelector<HTMLButtonElement>('[data-save]')!.click()
    await settle()
    const list = root.querySelector('[data-yaml-errors]')
    expect(list).not.toBeNull()
    const unknown = list!.querySelector('[data-yaml-error-field="spec.process.comand"]')!.textContent!
    expect(unknown).toContain('未知字段，是不是想写 command？')
    expect(unknown).toMatch(/第 \d+ 行/)
    expect(list!.querySelector('[data-yaml-error-field="spec.process.logs.keep"]')!.textContent).toContain(
      '应在 0 到 100 之间',
    )
    // The server's English text never reaches the page.
    expect(root.textContent).not.toContain('unknown field')
    // One alert, not a summary banner plus the list.
    expect(root.querySelector('[data-submit-error]')).toBeNull()
    expect(list!.textContent).toContain('有字段不正确')
  })

  it("shows system job reasons in the user's language", async () => {
    const { router } = await import('@/router')
    await router.push('/jobs')
    await settle()
    expect(root.textContent).toContain('自动修复：应运行但已停止')
    expect(root.textContent).not.toContain('auto-repair')
  })

  it('shows a log gap marker instead of a fragment', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/web')
    await settle()
    const src = FakeEventSource.instances.filter((s) => s.url.includes('/logs')).pop()
    expect(src).toBeDefined()
    src!.open()
    // happy-dom has no layout, so the virtual list renders no rows; the
    // marker row itself (LogViewer, data-log-gap) is only seen in a browser.
    src!.emit('gap', { time: new Date().toISOString(), text: '', gap: true })
    src!.emit('line', { time: new Date().toISOString(), text: 'after the rotation' })
    await settle()
    const { useLogsStore } = await import('@/stores/logs')
    const lines = useLogsStore().byUnit['local/process/web']!.lines
    expect(lines.map((l) => (l.gap ? '<gap>' : l.text))).toEqual(['<gap>', 'after the rotation'])
  })

  it('shows restart-required, links, the boot switch and the stop dialog on the detail page', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/web')
    await settle()
    expect(root.querySelector('[data-restart-required]')).not.toBeNull()
    expect(root.querySelector('[data-links] a')?.getAttribute('href')).toBe('http://127.0.0.1:8080/')
    // Links are shown once (quick buttons), not again in the facts table.
    expect(root.querySelectorAll('a[href="http://127.0.0.1:8080/"]')).toHaveLength(1)
    root.querySelector<HTMLElement>('[data-boot-toggle]')!.click()
    await settle()
    expect(
      requests.some((r) => r.method === 'POST' && r.url.endsWith('/units/local/process/web/actions/disable')),
    ).toBe(true)
    root.querySelector<HTMLButtonElement>('.head-actions [data-action="stop"]')!.click()
    await settle()
    expect(document.querySelector('[data-action-dialog]')).not.toBeNull()
    document.querySelector<HTMLElement>('[data-also-boot]')!.click()
    await settle()
    document.querySelector<HTMLButtonElement>('[data-action-confirm]')!.click()
    await settle()
    const stop = requests.filter((r) => r.url.endsWith('/actions/stop'))
    expect(stop).toHaveLength(1)
    expect(JSON.parse(stop[0]!.body!)).toMatchObject({ disable_boot: true })
  })

  it('duplicates a unit with an empty name and the same settings', async () => {
    const { router } = await import('@/router')
    await router.push('/units/new?from=local/process/down')
    await settle()
    expect(root.querySelectorAll('[data-template]')).toHaveLength(0)
    expect(root.querySelector<HTMLInputElement>('[data-field="metadata.name"] input')!.value).toBe('')
    expect(root.querySelector<HTMLInputElement>('[data-field="metadata.name"] input')!.disabled).toBe(false)
    expect(
      root.querySelector<HTMLInputElement>('[data-field="spec.process.command"] [data-arg="0"] input')!.value,
    ).toBe('/bin/true')
  })

  it('shows a job with its steps', async () => {
    const { router } = await import('@/router')
    await router.push('/jobs/j1')
    await settle()
    expect(root.querySelectorAll('[data-step]')).toHaveLength(2)
    expect(navActive()).toEqual(['jobs'])
  })

  it('selects units in the list and opens a batch preview for them', async () => {
    const { router } = await import('@/router')
    await router.push('/units')
    await settle()
    const boxes = root.querySelectorAll<HTMLElement>('.n-data-table-tbody .n-checkbox')
    expect(boxes.length).toBe(2)
    boxes[0]!.click()
    await settle()
    expect(root.querySelector('[data-batch-bar]')!.textContent).toContain('已选 1 个')
    const before = requests.length
    root.querySelector<HTMLButtonElement>('[data-batch-restart]')!.click()
    await settle()
    const dry = requests.slice(before).find((r) => r.url.startsWith('/api/v1/actions/batch'))!
    expect(JSON.parse(dry.body!)).toMatchObject({ action: 'restart', dry_run: true })
    expect(JSON.parse(dry.body!).targets.ids).toHaveLength(1)
    expect(document.querySelector('[data-batch-dialog]')).not.toBeNull()
    document.querySelector<HTMLElement>('.n-card-header__close')?.click()
    await settle()
  })

  it('manages groups in the settings: reorder, create, delete', async () => {
    const { router } = await import('@/router')
    await router.push('/settings')
    await settle()
    expect(
      [...root.querySelectorAll('[data-group-row]')].map((e) => e.getAttribute('data-group-row')),
    ).toEqual(['bot', 'web'])
    expect(root.querySelector('[data-group-undefined="demo"]')).not.toBeNull()
    let before = requests.length
    root.querySelector<HTMLButtonElement>('[data-group-down="bot"]')!.click()
    await settle()
    const puts = requests.slice(before).filter((r) => r.method === 'PUT')
    expect(puts.map((r) => [r.url, JSON.parse(r.body!).spec.order])).toEqual([
      ['/api/v1/groups/web', 10],
      ['/api/v1/groups/bot', 20],
    ])
    root.querySelector<HTMLButtonElement>('[data-group-create]')!.click()
    await settle()
    typeInto(document.querySelector<HTMLInputElement>('[data-group-name] input')!, 'ai')
    typeInto(document.querySelector<HTMLInputElement>('[data-group-title] input')!, '模型服务')
    await settle()
    before = requests.length
    document.querySelector<HTMLButtonElement>('[data-group-save]')!.click()
    await settle()
    const created = requests.slice(before).find((r) => r.method === 'PUT')!
    expect(created.url).toBe('/api/v1/groups/ai')
    expect(JSON.parse(created.body!).metadata).toEqual({ name: 'ai', title: '模型服务' })
    root.querySelector<HTMLButtonElement>('[data-group-delete="web"]')!.click()
    await settle()
    expect(document.querySelector('[data-group-delete-dialog]')!.textContent).toContain('不受影响')
    before = requests.length
    document.querySelector<HTMLButtonElement>('[data-group-delete-confirm]')!.click()
    await settle()
    expect(requests.slice(before).some((r) => r.method === 'DELETE' && r.url === '/api/v1/groups/web')).toBe(
      true,
    )
  })

  it('lists boots and shows one with the units that did not come up first', async () => {
    const { router } = await import('@/router')
    await router.push('/boots')
    await settle()
    expect(root.querySelector('[data-boot-link="b1"]')).not.toBeNull()
    expect(root.textContent).toContain('开机后有 2 个服务未就绪')
    await router.push('/boots/b1')
    await settle()
    const rows = [...root.querySelectorAll('[data-boot-unit]')]
    expect(rows.map((r) => r.getAttribute('data-outcome'))).toEqual(['failed', 'failed', 'ready', 'ready'])
    expect(root.querySelector('[data-boot-unit="local/process/model"]')!.textContent).toContain(
      '到时仍在启动：健康检查还没有通过（启动中）',
    )
    // A unit the boot job did not start says why instead of a bare dash.
    expect(root.querySelector('[data-boot-unit="local/process/demo-was-up"]')!.textContent).toContain(
      '未拉起（已在运行）',
    )
    expect(root.querySelector('[data-boot-unit="local/process/web"]')!.textContent).not.toContain('拉起 —')
    expect(rows[0]!.querySelector('[data-boot-reason]')!.textContent).toContain(
      '启动失败：/srv/app/run.sh 不是可执行文件（缺少执行权限）',
    )
    // The raw error only behind 技术细节 (collapsed).
    expect(rows[0]!.querySelector('[data-boot-reason]')!.textContent).not.toContain(
      'is not an executable file',
    )
    const tech = root.querySelector('[data-boot-technical="local/process/down"]')!
    expect(tech.textContent).toContain('技术细节')
    expect(tech.textContent).not.toContain('is not an executable file')
    expect(root.querySelector('[data-boot-verdict]')!.getAttribute('data-boot-verdict')).toBe('bad')
  })

  it('shows a batch job summary and why steps were skipped', async () => {
    const { router } = await import('@/router')
    await router.push('/jobs/jb')
    await settle()
    expect(root.querySelector('[data-job-summary]')!.textContent).toContain('成功 0，失败 1，跳过 1')
    expect(root.querySelector('[data-skip-reason]')!.textContent).toContain('依赖的 down 未成功')
  })

  it('shows the docker panel with attributes, the boot mismatch and its two resolutions', async () => {
    const { router } = await import('@/router')
    listDocker = true
    const { useUnitsStore } = await import('@/stores/units')
    await useUnitsStore().resync()
    await router.push('/units/local/docker/box')
    await settle()
    const panel = root.querySelector('[data-docker-panel]')!
    expect(panel.querySelector('[data-attr="image"]')!.textContent).toBe('nginx:alpine')
    expect(panel.querySelector('[data-attr="ports"]')!.textContent).toBe('0.0.0.0:8080→80/tcp')
    expect(panel.textContent).not.toContain('OPS_FAKE_SECRET')
    expect(root.querySelector('[data-capability-notes]')!.textContent).toContain('日志驱动 none 不支持读取')
    expect(root.querySelector('[data-unregister-note]')!.textContent).toContain('不会停止或删除容器')
    const banner = root.querySelector('[data-boot-mismatch]')!
    expect(banner.textContent).toContain('开机行为与容器重启策略不一致')
    for (const [btn, path, text] of [
      ['[data-boot-push]', '/actions/boot-push', '从 no 改为 unless-stopped'],
      ['[data-boot-pull]', '/actions/boot-pull', '容器的重启策略不变'],
    ] as const) {
      const before = requests.length
      root.querySelector<HTMLButtonElement>(btn)!.click()
      await settle()
      expect(document.querySelector('[data-boot-sync-dialog]')!.textContent).toContain(text)
      document.querySelector<HTMLButtonElement>('[data-boot-sync-confirm]')!.click()
      await settle()
      expect(
        requests
          .slice(before)
          .some((r) => r.method === 'POST' && r.url.endsWith('/units/local/docker/box' + path)),
      ).toBe(true)
    }
    // Deleting a docker unit is "取消纳管" and says the container stays.
    expect(root.querySelector('[data-delete]')!.textContent).toContain('取消纳管')
    root.querySelector<HTMLButtonElement>('[data-delete]')!.click()
    await settle()
    expect(document.querySelector('[data-delete-text]')!.textContent).toContain('不会被停止或删除')
    document.querySelector<HTMLElement>('.n-card-header__close')?.click()
    await settle()
  })

  it('asks before the boot switch changes a container restart policy, naming old and new', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/docker/web2')
    await settle()
    const before = requests.length
    root.querySelector<HTMLElement>('[data-boot-toggle]')!.click()
    await settle()
    expect(requests.slice(before).some((r) => r.url.endsWith('/actions/disable'))).toBe(false)
    expect(document.querySelector('[data-boot-confirm-dialog]')!.textContent).toContain(
      '重启策略从 unless-stopped 改为 no',
    )
    document.querySelector<HTMLButtonElement>('[data-boot-confirm]')!.click()
    await settle()
    expect(
      requests
        .slice(before)
        .some((r) => r.method === 'POST' && r.url.endsWith('/units/local/docker/web2/actions/disable')),
    ).toBe(true)
  })

  it('filters the unit list by source and shows reasons and the mismatch badge', async () => {
    const { router } = await import('@/router')
    await router.push('/units?provider=docker')
    await settle()
    const cells = [...root.querySelectorAll('[data-provider-cell]')].map((e) =>
      e.getAttribute('data-provider-cell'),
    )
    expect(cells).toEqual(['docker', 'docker', 'docker', 'docker', 'docker'])
    expect(root.querySelector('[data-mismatch-badge="local/docker/box"]')).not.toBeNull()
    expect(root.textContent).toContain('容器 gone 不存在')
    listDocker = false
  })

  it('labels running-but-should-stop, flapping and unknown units honestly, without server English', async () => {
    const { router } = await import('@/router')
    const { useUnitsStore } = await import('@/stores/units')
    listDocker = true
    await useUnitsStore().resync()
    await router.push('/')
    await settle()
    // (1) a running unit that should not run is never "应开未开".
    expect(root.querySelector('[data-tile="should_stop"]')!.textContent).toContain('不该运行却在运行')
    expect(root.querySelector('[data-tile="should_stop"] .num')!.textContent).toBe('1')
    expect(root.querySelector('[data-tile="drifted"] .num')!.textContent).toBe('3') // down, gone, broken; not worker
    const rows = [...root.querySelectorAll('.rows .row')]
    const workerRow = rows.find((r) => r.querySelector('.name')!.textContent === 'worker')!
    expect(workerRow.textContent).toContain('不该运行却在运行')
    expect(workerRow.textContent).not.toContain('应开未开')
    // (4) a crash-looping unit is listed and tagged even while running.
    const crashy = rows.find((r) => r.querySelector('.name')!.textContent === 'crashy')!
    expect(crashy.querySelector('[data-flapping]')!.textContent).toContain('频繁重启：10 分钟内 4 次')
    // ... and never wears the green "正常": its badge, its group chip and
    // the tiles say 频繁重启 (web, box, web2 are 正常).
    expect(crashy.querySelector('[data-state]')!.getAttribute('data-state')).toBe('flapping')
    expect(root.querySelector('[data-chip-state="flapping"]')!.textContent).toContain('crashy')
    expect(root.querySelector('[data-tile="flapping"] .num')!.textContent).toBe('1')
    expect(root.querySelector('[data-tile="ok"] .num')!.textContent).toBe('3')
    // A process start failure: localised cause and path, no raw error.
    const brokenRow = rows.find((r) => r.querySelector('.name')!.textContent === 'broken')!
    expect(brokenRow.textContent).toContain('启动失败：找不到可执行文件 /srv/does-not-exist')
    expect(root.textContent).not.toContain('no such file')
    // (3) the localised reason only; never the server's English message.
    expect(root.textContent).toContain('容器 gone 不存在')
    expect(root.textContent).not.toContain('does not exist')
    expect(root.querySelector('[data-tile="unknown"]')).toBeNull()
    expect(root.querySelector('[data-provider-unreachable]')).toBeNull()

    // (2) Docker unreachable: "状态未知", one banner, units collapsed under it.
    // crashy keeps its stale flapping flag: it still belongs under the banner.
    const outage = [dockerUnits[0]!, dockerUnits[1]!, dockerUnits[4]!]
    const saved = outage.map((u) => u.status)
    for (const u of outage) {
      u.status = {
        ...u.status,
        sync: 'unknown',
        phase: 'unknown',
        provider_unavailable: true,
        reason_code: 'docker_unavailable',
        reason_params: {
          cause: 'connection_refused',
          detail: 'Get "http://docker/version": dial unix /x: connect: connection refused',
        },
        message: 'docker unavailable: dial unix /x: connect: connection refused',
      }
    }
    await useUnitsStore().resync()
    await settle()
    const banners = root.querySelectorAll('[data-provider-unreachable]')
    expect(banners).toHaveLength(1)
    expect(banners[0]!.getAttribute('data-provider-unreachable')).toBe('docker')
    expect(banners[0]!.textContent).toContain('无法连接 Docker：连接被拒绝')
    expect(banners[0]!.textContent).toContain('3 个服务')
    expect(root.querySelector('[data-tile="unknown"] .num')!.textContent).toBe('3')
    expect(root.querySelector('[data-tile="flapping"]')).toBeNull()
    expect(root.textContent).not.toContain('dial unix')
    const attention = [...root.querySelectorAll('.rows .name')].map((e) => e.textContent)
    expect(attention).not.toContain('box')
    expect(attention).not.toContain('web2')
    expect(attention).not.toContain('crashy')

    // On the detail page: the localised cause; the raw detail stays folded away.
    await router.push('/units/local/docker/box')
    await settle()
    expect(root.textContent).toContain('连接被拒绝')
    expect(root.textContent).not.toContain('dial unix')
    outage.forEach((u, i) => (u.status = saved[i]!))
    listDocker = false
  })

  it('labels every timeline entry and hides no-op transitions', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/broken')
    await settle()
    const items = [...root.querySelectorAll('[data-event-type]')]
    expect(items.map((e) => e.getAttribute('data-event-type'))).toEqual([
      'unit.status_changed',
      'unit.phase_changed',
    ])
    const text = items.map((e) => e.textContent).join('|')
    expect(text).toContain('状态说明：启动失败')
    expect(text).toContain('阶段：已停止 → 失败')
    expect(text).not.toContain('unit.status_changed')
    expect(text).not.toContain('未知 → 未知')
  })

  it('confirms an unregister with "已取消纳管", not "已提交删除"', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/docker/web2')
    await settle()
    root.querySelector<HTMLButtonElement>('[data-delete]')!.click()
    await settle()
    document.querySelector<HTMLButtonElement>('[data-delete-confirm]')!.click()
    await settle()
    expect(document.body.textContent).toContain('已取消纳管')
    expect(document.body.textContent).not.toContain('已提交删除')
  })

  it('lists the inbox with a nav badge that follows discovered.changed, columns from attributes', async () => {
    const { router } = await import('@/router')
    const { useDiscoveryStore } = await import('@/stores/discovery')
    await useDiscoveryStore().load()
    await settle()
    expect(root.querySelector('[data-nav="inbox"] [data-nav-badge]')!.textContent).toContain('2')
    await router.push('/inbox')
    await settle()
    const rows = [...root.querySelectorAll('[data-inbox-row]')].map((e) => e.textContent)
    expect(rows).toEqual(['Inbox-Backup', 'inbox-cache'])
    const head = root.querySelector('[data-inbox] thead')!.textContent
    for (const col of ['名称', '来源', '状态', '镜像', '重启策略']) expect(head).toContain(col)
    expect(head).not.toContain('state') // the provider's raw state repeats 状态
    expect(root.querySelector('[data-attr-cell="image"]')!.textContent).toBe('fake/backup:2')
    expect(root.querySelector('[data-inbox]')!.textContent).toContain('已退出')

    // A container appears: the event updates the badge and the list.
    inbox.items.push(inboxItem('fresh', 'running', 'no', 'fake/new:1', false))
    inbox.count = 3
    const src = FakeEventSource.instances.find((s) => s.url.startsWith('/api/v1/events/stream'))!
    src.emit('discovered.changed', {
      id: 900,
      type: 'discovered.changed',
      version: 1,
      time: new Date().toISOString(),
      data: { count: 3, providers: { docker: 3 } },
    })
    await new Promise((r) => setTimeout(r, 250))
    await settle()
    expect(root.querySelector('[data-nav="inbox"] [data-nav-badge]')!.textContent).toContain('3')
    expect([...root.querySelectorAll('[data-inbox-row]')].map((e) => e.textContent)).toContain('fresh')
    inbox.items.pop()
    inbox.count = 2
  })

  it('adopts with a field error on a taken name, never renaming silently', async () => {
    root.querySelector<HTMLButtonElement>('[data-adopt="Inbox-Backup"]')!.click()
    await settle()
    const dlg = document.querySelector('[data-adopt-dialog]')!
    const input = dlg.querySelector<HTMLInputElement>('[data-adopt-name] input')!
    expect(input.value).toBe('inbox-backup')
    expect(dlg.querySelector('[data-adopt-enabled]')!.className).not.toContain('n-switch--active')
    expect(dlg.querySelector('[data-adopt-enabled-note]')!.textContent).toContain('不会修改容器')
    dlg.querySelector<HTMLButtonElement>('[data-adopt-submit]')!.click()
    await settle()
    expect(document.querySelector('[data-adopt-name-error]')!.textContent).toContain('"inbox-backup"已存在')
    expect(input.value).toBe('inbox-backup')
    input.value = 'backup'
    input.dispatchEvent(new Event('input'))
    await settle()
    document.querySelector<HTMLButtonElement>('[data-adopt-dialog] [data-adopt-submit]')!.click()
    await settle()
    const sent = requests
      .filter((r) => r.url.includes('/discovered/docker/Inbox-Backup/adopt'))
      .map((r) => JSON.parse(r.body ?? '{}'))
    expect(sent.at(-1)).toMatchObject({ name: 'backup', enabled: false, protected: false })
    expect(document.body.textContent).toContain('已纳管：backup')
  })

  it('renders the inbox as cards at phone width, with full button labels', async () => {
    const { router } = await import('@/router')
    const happy = (
      window as unknown as { happyDOM?: { setViewport(v: { width: number; height: number }): void } }
    ).happyDOM
    happy?.setViewport({ width: 375, height: 800 })
    await router.push('/')
    await settle()
    await router.push('/inbox')
    await settle()
    const card = root.querySelector('[data-inbox-card="Inbox-Backup"]')
    expect(card).not.toBeNull()
    expect(root.querySelector('[data-inbox] table')).toBeNull()
    expect(card!.querySelector('[data-adopt="Inbox-Backup"]')!.textContent).toBe('纳管…')
    expect(card!.querySelector('[data-attr-cell="image"]')!.getAttribute('title')).toBe('fake/backup:2')
    expect(card!.textContent).toContain('重启策略')
    happy?.setViewport({ width: 1024, height: 768 })
    await router.push('/')
    await settle()
    await router.push('/inbox')
    await settle()
    expect(root.querySelector('[data-inbox] table')).not.toBeNull()
  })

  it('offers the existing groups in the adopt dialog and flags a new one', async () => {
    root.querySelector<HTMLButtonElement>('[data-adopt="inbox-cache"]')!.click()
    await settle()
    const dlg = document.querySelector('[data-adopt-dialog]')!
    expect(dlg.querySelector('[data-group-picker]')).not.toBeNull()
    document.querySelector<HTMLElement>('[data-adopt-dialog] .n-card-header__close')?.click()
    await settle()
  })

  it('adopts a selection as one job and shows the partial failure', async () => {
    root.querySelector<HTMLElement>('[data-select="Inbox-Backup"]')!.click()
    root.querySelector<HTMLElement>('[data-select="inbox-cache"]')!.click()
    await settle()
    root.querySelector<HTMLButtonElement>('[data-adopt-selected]')!.click()
    await settle()
    const dlg = document.querySelector('[data-object-job="adopt"]')!
    expect(dlg.textContent).toContain('（服务名 inbox-backup）')
    dlg.querySelector<HTMLButtonElement>('[data-object-job-run]')!.click()
    await settle()
    const body = JSON.parse(requests.filter((r) => r.url.endsWith('/discovered/adopt')).at(-1)!.body!)
    expect(body.items).toEqual([
      { object: { provider: 'docker', name: 'Inbox-Backup' } },
      { object: { provider: 'docker', name: 'inbox-cache' } },
    ])
    expect(document.querySelector('[data-object-job-summary]')!.textContent).toContain('成功 1 个，失败 1 个')
    expect(
      document.querySelector('[data-object-step="inbox-cache"] [data-object-step-error]')!.textContent,
    ).toContain('已有同名服务：inbox-cache')
    document.querySelector<HTMLElement>('[data-object-job="adopt"] .n-card-header__close')?.click()
    await settle()
  })

  it('ignores, lists the ignored and unignores', async () => {
    root.querySelector<HTMLButtonElement>('[data-ignore="inbox-cache"]')!.click()
    await settle()
    expect(
      requests.some((r) => r.method === 'POST' && r.url.endsWith('/discovered/docker/inbox-cache/ignore')),
    ).toBe(true)
    expect(document.body.textContent).toContain('已忽略：inbox-cache')
    const ign = root.querySelector('[data-inbox-ignored]')!
    expect(ign.textContent).toContain('已忽略（1）')
    ign.querySelector<HTMLElement>('.n-collapse-item__header-main')!.click()
    await settle()
    expect(ign.querySelector('[data-ignored-row="old-thing"]')!.textContent).toContain('对象已不存在')
    ign.querySelector<HTMLButtonElement>('[data-unignore="old-thing"]')!.click()
    await settle()
    expect(
      requests.some((r) => r.method === 'POST' && r.url.endsWith('/discovered/docker/old-thing/unignore')),
    ).toBe(true)
  })

  it('says why the inbox is empty when Docker is unavailable, and offers adopting on the new-service page', async () => {
    const { router } = await import('@/router')
    const saved = { items: inbox.items, providers: inbox.providers }
    inbox.items = []
    inbox.providers = [
      {
        provider: 'docker',
        available: false,
        count: 0,
        reason_code: 'docker_unavailable',
        reason_params: { cause: 'socket_missing', detail: 'dial unix /x: no such file or directory' },
      },
    ]
    const { useDiscoveryStore } = await import('@/stores/discovery')
    await useDiscoveryStore().load()
    await settle()
    const alert = root.querySelector('[data-inbox-unavailable="docker"]')!
    expect(alert.textContent).toContain('找不到 Docker 的 socket')
    expect(root.textContent).not.toContain('dial unix')
    expect(root.textContent).not.toContain('没有未纳管的对象')
    Object.assign(inbox, saved)
    await useDiscoveryStore().load()
    await router.push('/units/new')
    await settle()
    expect(root.querySelector('[data-adopt-entry="docker"]')!.textContent).toContain('纳管已有容器')
    root.querySelector<HTMLElement>('[data-adopt-entry="docker"]')!.click()
    await settle()
    expect(router.currentRoute.value.name).toBe('inbox')
    expect(router.currentRoute.value.query.provider).toBe('docker')
  })

  it('reported no errors after the M1 pages (batch 1 and 2)', () => {
    expect(errors).toEqual([])
  })
})
