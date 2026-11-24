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
  if (path === '/api/v1/units') return jsonResponse(200, { items: units })
  if (path?.startsWith('/api/v1/units/')) return jsonResponse(200, units[0])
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
  if (path === '/api/v1/jobs') return jsonResponse(200, { items: [] })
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
})
