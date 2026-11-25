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
  if (path === '/api/v1/units') return jsonResponse(200, { items: units })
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
  if (path?.includes('/actions/')) return jsonResponse(202, job('queued', { action: 'unit.stop' }))
  if (path === '/api/v1/units/local/process/web') return jsonResponse(200, units[1])
  if (path?.startsWith('/api/v1/units/')) return jsonResponse(200, units[0])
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
      groups: [],
      spec_problems: specProblems,
      boot: {
        id: 'b1',
        started_at: new Date(Date.now() - 3600_000).toISOString(),
        detected_at: new Date().toISOString(),
        units: [],
      },
    })
  if (path === '/api/v1/actions/batch')
    return jsonResponse(202, {
      id: 'j1',
      action: 'unit.start',
      targets: [],
      principal: { kind: 'user', id: 'u1' },
      state: 'queued',
      created_at: new Date().toISOString(),
    })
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
    const btn = root.querySelector<HTMLButtonElement>('[data-start-all]')
    expect(btn).not.toBeNull()
    expect(root.textContent).toContain('已运行')
    expect(root.textContent).not.toContain('个就绪')
    btn!.click()
    await settle()
    const batch = requests.find((r) => r.method === 'POST' && r.url.startsWith('/api/v1/actions/batch'))
    expect(batch).toBeDefined()
    expect(JSON.parse(batch!.body ?? '{}')).toMatchObject({
      action: 'start',
      targets: { ids: ['local/process/down'] },
    })
  })

  it('highlights exactly the navigation entry of the current page', async () => {
    const { router } = await import('@/router')
    expect(navActive()).toEqual(['overview'])
    for (const [path, want] of [
      ['/units', 'units'],
      ['/units/local/process/down', 'units'],
      ['/jobs', 'jobs'],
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
  })

  it("shows system job reasons in the user's language", async () => {
    const { router } = await import('@/router')
    await router.push('/jobs')
    await settle()
    expect(root.textContent).toContain('自动修复：应运行但已停止')
    expect(root.textContent).not.toContain('auto-repair')
  })

  it('shows restart-required, links, the boot switch and the stop dialog on the detail page', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/web')
    await settle()
    expect(root.querySelector('[data-restart-required]')).not.toBeNull()
    expect(root.querySelector('[data-links] a')?.getAttribute('href')).toBe('http://127.0.0.1:8080/')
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

  it('reported no errors after the M1 pages', () => {
    expect(errors).toEqual([])
  })
})
