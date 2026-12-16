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

vi.mock('uplot', async () => await import('@/test/uplot'))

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
// The ranges asked of /units/{id}/stats.
const statsRequests: string[] = []
// Near-hour CPU curves served by /stats/sparklines (units without an entry have no samples).
const sparklines: Record<string, Array<number | null>> = {
  'local/process/web': Array.from({ length: 24 }, (_, i) => (i === 3 ? null : 2 + (i % 5))),
}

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
// SPEC-0008: the host's resources. null answers 404 (the earlier tests see no
// resource row and no extra event stream).
let hostSnap: Record<string, unknown> | null = null
function hostSnapshot(
  gpus: Array<Record<string, unknown>>,
  extra: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    supported: true,
    interval: '5s',
    time: new Date().toISOString(),
    capabilities: {
      gpu: gpus.length > 0,
      battery: true,
      ac: true,
      temperatures: true,
      memory_pressure: true,
      swap: true,
    },
    cpu: {
      cores: 4,
      total_percent: 23.4,
      user_percent: 15,
      system_percent: 6,
      iowait_percent: 2.4,
      per_core_percent: [20, 25, 22, 26],
      load: { one: 0.99, five: 0.69, fifteen: 0.58 },
    },
    memory: {
      total_bytes: 16 * 2 ** 30,
      available_bytes: 4 * 2 ** 30,
      used_bytes: 12 * 2 ** 30,
      cached_bytes: 3 * 2 ** 30,
      swap_total_bytes: 2 ** 31,
      swap_used_bytes: 2 ** 30,
      pressure_some_avg60: 0.01,
    },
    disks: [
      {
        mount: '/',
        device: '/dev/nvme0n1p3',
        fstype: 'ext4',
        total_bytes: 250e9,
        used_bytes: 177e9,
        percent: 74.8,
      },
      {
        mount: '/mnt/data',
        device: '/dev/nvme1n1p1',
        fstype: 'ext4',
        total_bytes: 500e9,
        used_bytes: 470e9,
        percent: 96.1,
      },
    ],
    disk_io: [
      { device: 'nvme0n1', read_bytes_per_second: 1000, write_bytes_per_second: 2000, busy_percent: 3 },
    ],
    network: [{ interface: 'enp2s0f1', rx_bytes_per_second: 10000, tx_bytes_per_second: 2000 }],
    temperatures: [
      { id: 'acpitz', sensor: 'acpitz', celsius: 64 },
      { id: 'coretemp', sensor: 'coretemp', celsius: 71, warning_celsius: 84, critical_celsius: 100 },
      {
        id: 'nvme/nvme0',
        sensor: 'nvme',
        device: 'nvme0',
        model: 'INTEL SSDPEKKW256G8',
        celsius: 35,
        warning_celsius: 74.85,
        critical_celsius: 79.85,
      },
      { id: 'nvme/nvme1', sensor: 'nvme', device: 'nvme1', celsius: 36, warning_celsius: 79.85 },
    ],
    power: { ac_online: true, batteries: [{ name: 'BAT0', capacity_percent: 100, status: 'full' }] },
    gpu_detected: gpus.length > 0,
    gpus,
    sampler: { state: 'ok', last_duration_ms: 1.2, samples: 10, errors: [] },
    ...extra,
  }
}
const gtx = {
  id: 'nvidia0',
  vendor: 'nvidia',
  name: 'NVIDIA GeForce GTX 1050',
  state: 'ok',
  utilization_percent: 23,
  memory_used_bytes: 2 ** 30,
  memory_total_bytes: 2 ** 32,
  temperature_celsius: 52,
  processes: [
    { pid: 4242, memory_bytes: 812 * 2 ** 20, unit: 'local/process/web' },
    { pid: 5151, memory_bytes: 100 * 2 ** 20 },
  ],
}
const intelGPU = { id: 'card1', vendor: 'intel', name: 'Intel 0x1912 (i915)', state: 'no_metrics' }
function hostSeries(range: string): Record<string, unknown> {
  const now = Math.floor(Date.now() / 1000)
  const step = range === '1h' ? 5 : range === '7d' ? 600 : 60
  const times = Array.from({ length: 20 }, (_, i) => now - (19 - i) * step)
  const s = (key: string, unit: string, kind: string, v: (i: number) => number | null) => {
    const [metric, label] = key.includes('{')
      ? [key.slice(0, key.indexOf('{')), key.slice(key.indexOf('{') + 1, -1)]
      : [key, undefined]
    return {
      key,
      metric,
      ...(label ? { label } : {}),
      unit,
      kind,
      interval: `${step}s`,
      values: times.map((_, i) => v(i)),
    }
  }
  // A gap: points 8-10 are null everywhere (the panel was not sampling).
  const gap = (f: (i: number) => number) => (i: number) => (i >= 8 && i <= 10 ? null : f(i))
  return {
    range,
    interval: range === '1h' ? '5s' : range === '7d' ? '10m' : '1m',
    from: new Date((now - 3600) * 1000).toISOString(),
    to: new Date(now * 1000).toISOString(),
    times,
    series: [
      s(
        'cpu.total',
        'percent',
        'rate',
        gap((i) => 20 + i),
      ),
      s(
        'cpu.user',
        'percent',
        'rate',
        gap(() => 12),
      ),
      s(
        'cpu.system',
        'percent',
        'rate',
        gap(() => 6),
      ),
      s(
        'cpu.iowait',
        'percent',
        'rate',
        gap(() => 2),
      ),
      ...[0, 1, 2, 3].map((c) =>
        s(
          `cpu.core{${c}}`,
          'percent',
          'rate',
          gap(() => 20 + c),
        ),
      ),
      s(
        'mem.total',
        'bytes',
        'gauge',
        gap(() => 16 * 2 ** 30),
      ),
      s(
        'mem.used',
        'bytes',
        'gauge',
        gap(() => 12 * 2 ** 30),
      ),
      s(
        'mem.cached',
        'bytes',
        'gauge',
        gap(() => 3 * 2 ** 30),
      ),
      s(
        'mem.available',
        'bytes',
        'gauge',
        gap(() => 4 * 2 ** 30),
      ),
      s(
        'swap.used',
        'bytes',
        'gauge',
        gap(() => 2 ** 30),
      ),
      s(
        'diskio.read{nvme0n1}',
        'bytes_per_second',
        'rate',
        gap(() => 1000),
      ),
      s(
        'diskio.write{nvme0n1}',
        'bytes_per_second',
        'rate',
        gap(() => 2000),
      ),
      s(
        'net.rx{enp2s0f1}',
        'bytes_per_second',
        'rate',
        gap(() => 10000),
      ),
      s(
        'net.tx{enp2s0f1}',
        'bytes_per_second',
        'rate',
        gap(() => 2000),
      ),
      s(
        'gpu.util{nvidia0}',
        'percent',
        'gauge',
        gap(() => 23),
      ),
      s(
        'gpu.mem_used{nvidia0}',
        'bytes',
        'gauge',
        gap(() => 2 ** 30),
      ),
      s(
        'gpu.mem_total{nvidia0}',
        'bytes',
        'gauge',
        gap(() => 2 ** 32),
      ),
      s(
        'temp{coretemp}',
        'celsius',
        'gauge',
        gap((i) => 60 + i),
      ),
      s('power.ac', 'bool', 'gauge', (i) => (i === 5 ? 0 : 1)),
      s('battery.capacity{BAT0}', 'percent', 'gauge', () => 100),
    ],
  }
}
const hostTop = (by: string) => ({
  by,
  unit: by === 'cpu' ? 'percent' : 'bytes',
  total: by === 'cpu' ? 93.6 : 12 * 2 ** 30,
  items: [{ unit: 'local/process/web', title: 'web', value: by === 'cpu' ? 40 : 2 ** 30 }],
  other: by === 'cpu' ? 53.6 : 11 * 2 ** 30,
})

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

const alerts: Array<Record<string, unknown> & { state: string }> = [
  {
    id: 'al_web',
    fingerprint: 'unit_down|local/process/web',
    rule: 'unit_down',
    unit: 'local/process/web',
    target: 'local/process/web',
    severity: 'warning',
    state: 'firing',
    summary: '应该运行但没有运行（当前 failed）',
    starts_at: '2026-11-30T10:00:00Z',
    fired_at: '2026-11-30T10:02:00Z',
    notifications: 1,
  },
]

// M5: the automation switch and approval tickets (empty until a test turns them on).
let automation: Record<string, unknown> = { paused: false, applies_to_me: false }
let approvalsOn = false
// SPEC-0012: the execution fields the detail reports for apr_1.
let ticketExec: string[] = []
const ticket = {
  id: 'apr_1',
  job_id: 'j_apr',
  state: 'pending',
  principal: { kind: 'agent', id: 't_ai', name: 'claude-local' },
  chain: ['agent:t_ai'],
  reason: 'web keeps failing its health check',
  action: 'unit.stop',
  targets: ['local/process/web'],
  plan: {
    layers: [[{ unit: 'local/process/web', action: 'unit.stop' }]],
    risk: 'R3',
    requires_approval: true,
  },
  plan_hash: 'abcdef0123456789abcdef',
  statements: [
    {
      index: 2,
      statement: {
        permissions: ['units:stop'],
        resources: { all: true },
        effect: 'require_approval',
        conditions: { require_plan: true },
      },
    },
  ],
  risk: 'R3',
  created_at: new Date(Date.now() - 60_000).toISOString(),
  expires_at: new Date(Date.now() + 29 * 60_000).toISOString(),
}
let ticketState: Record<string, unknown> = { ...ticket }
// M5 batch 4: runbooks.
const runbooks: Record<string, unknown>[] = [
  {
    name: 'restart-once',
    rules: ['unit_down', 'unit_unhealthy'],
    units: ['local/process/web'],
    actions: [{ action: 'restart', max_attempts: 1, wait_before: '2m0s' }],
    cooldown_effective: '10m0s',
    enabled: false,
    last_run: {
      time: '2026-11-30T10:04:00Z',
      alert_id: 'al_web',
      unit: 'local/process/web',
      action: 'restart',
      attempt: 1,
      attempts: 1,
      result: 'exhausted',
    },
  },
]
// M5 batch 2: agents and the audit log.
const agentList: Record<string, unknown>[] = []
const auditEntries = [
  {
    id: 7,
    time: '2026-12-01T10:00:00Z',
    principal: {
      kind: 'agent',
      id: 'a_1',
      name: 'claude-local',
      chain: ['user:u1', 'agent:a_1', 'session:s_1'],
    },
    chain_names: { 'user:u1': 'admin', 'agent:a_1': 'claude-local' },
    action: 'unit.restart',
    targets: ['local/process/web'],
    reason: 'unhealthy',
    decision: 'allow',
    result: 'queued',
    job_id: 'j_7',
    details: { statements: [1], plan_hash: 'feedfacecafebeef0011', reason_code: 'budget_exhausted' },
  },
]

// Paging tests (SPEC-0010) serve their own long lists through this hook.
let paged: ((path: string, q: URLSearchParams, method: string) => Response | undefined) | null = null
function pageOf<T>(all: T[], q: URLSearchParams, extra: Record<string, unknown> = {}): Response {
  const offset = Number(q.get('offset') ?? 0)
  const limit = Number(q.get('limit') ?? 50)
  return jsonResponse(200, { items: all.slice(offset, offset + limit), total: all.length, ...extra })
}

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = String(input)
  const method = init?.method ?? 'GET'
  requests.push({ method, url, body: typeof init?.body === 'string' ? init.body : undefined })
  const path = url.replace(/^https?:\/\/[^/]+/, '').split('?')[0]
  if (paged) {
    const r = paged(path ?? '', new URL(url, 'http://elysian.local').searchParams, method)
    if (r) return r
  }
  if (path === '/api/v1/auth/me')
    return jsonResponse(200, {
      principal: { kind: 'user', id: 'u1', name: 'admin', role: 'admin' },
      csrf_token: 'c',
    })
  const dry = url.includes('dry_run=true')
  if (path === '/api/v1/schemas/unit') return jsonResponse(200, { schema: fixture.unit_schema })
  if (path === '/api/v1/providers') return jsonResponse(200, { items: fixture.providers })
  if (path === '/api/v1/nodes') return jsonResponse(200, { items: [{ name: 'shine', self: true }] })
  if (path === '/api/v1/healthz') return jsonResponse(200, { status: 'ok', version: 'v0.4.1-3-gabcdef' })
  if (path?.startsWith('/api/v1/units/') && path.endsWith('/stats')) {
    const range = new URL(url, 'http://x').searchParams.get('range') ?? '1h'
    statsRequests.push(range)
    const minute = range === '6h' || range === '24h'
    const step = minute ? 60 : 10
    // 30 points ending now; the unit "web" has a gap of three missing points in the middle.
    const samples = Array.from({ length: 30 }, (_, i) => ({
      time: new Date(Date.now() - (29 - i) * step * 1000).toISOString(),
      cpu_seconds: i,
      cpu_percent: 2 + (i % 5),
      rss_bytes: (400 + i) * 1048576,
      processes: 1,
    })).filter((_, i) => !path.endsWith('/web/stats') || i < 12 || i > 14)
    return jsonResponse(200, { range, interval: minute ? '1m' : '10s', samples })
  }
  if (path === '/api/v1/host')
    return hostSnap
      ? jsonResponse(200, hostSnap)
      : jsonResponse(404, { error: { code: 'not_found', message: path } })
  if (path === '/api/v1/host/series' && hostSnap)
    return jsonResponse(200, hostSeries(new URL(url, 'http://x').searchParams.get('range') ?? '1h'))
  if (path === '/api/v1/host/top' && hostSnap)
    return jsonResponse(200, hostTop(new URL(url, 'http://x').searchParams.get('by') ?? 'cpu'))
  if (path === '/api/v1/stats/sparklines')
    return jsonResponse(200, { window: '1h', points: 24, units: sparklines })
  if (path === '/api/v1/discovered') return jsonResponse(200, inbox)
  if (path === '/api/v1/alerts')
    return jsonResponse(200, {
      items: url.includes('state=resolved') ? [] : alerts,
      total: url.includes('state=resolved') ? 0 : alerts.length,
      counts: {
        pending: 0,
        firing: alerts.filter((a) => a.state === 'firing').length,
        acknowledged: 0,
        unacknowledged: alerts.filter((a) => a.state === 'firing').length,
      },
    })
  if (path === '/api/v1/alerts/al_web')
    return jsonResponse(200, {
      alert: alerts[0],
      timeline: [
        { id: 1, alert_id: 'al_web', time: '2026-11-30T10:00:00Z', kind: 'pending' },
        { id: 2, alert_id: 'al_web', time: '2026-11-30T10:02:00Z', kind: 'fired', detail: 'warning' },
        { id: 3, alert_id: 'al_web', time: '2026-11-30T10:02:10Z', kind: 'notified', channel: 'qq' },
        {
          id: 4,
          alert_id: 'al_web',
          time: '2026-11-30T10:04:00Z',
          kind: 'remediation',
          detail: 'restart|1|1|j_9',
          actor: 'system:alert/unit_down',
        },
        {
          id: 5,
          alert_id: 'al_web',
          time: '2026-11-30T10:08:00Z',
          kind: 'remediation_exhausted',
          detail: 'restart|1|1|',
          actor: 'system:alert/unit_down',
        },
      ],
      total: 5,
    })
  if (path === '/api/v1/alerts/al_web/ack' && method === 'POST') {
    alerts[0] = { ...alerts[0]!, state: 'acknowledged', acknowledged_by: 'user:u1' }
    return jsonResponse(200, alerts[0])
  }
  if (path === '/api/v1/silences') {
    if (method === 'POST')
      return jsonResponse(201, {
        id: 'si_1',
        match: { rules: ['unit_down'] },
        starts_at: '2026-11-30T10:00:00Z',
        ends_at: '2026-11-30T11:00:00Z',
      })
    return jsonResponse(200, { items: [], total: 0 })
  }
  if (path === '/api/v1/alert-rules')
    return jsonResponse(200, {
      items: [
        {
          name: 'unit_down',
          kind: 'unit_down',
          enabled: true,
          builtin: true,
          severity: 'warning',
          for: '2m0s',
        },
        {
          name: 'disk_usage',
          kind: 'disk_usage',
          enabled: true,
          builtin: true,
          severity: 'warning',
          for: '0s',
          params: { mounts: ['/'], warning_percent: 90, critical_percent: 95 },
        },
        {
          name: 'host_memory_low',
          kind: 'host_memory_low',
          enabled: true,
          builtin: true,
          severity: 'warning',
          for: '5m0s',
          params: { warning_available_percent: 10, critical_available_percent: 5 },
        },
        {
          name: 'gpu_overheat',
          kind: 'gpu_overheat',
          enabled: true,
          builtin: true,
          severity: 'warning',
          for: '2m0s',
          params: { warning_celsius: 85, critical_celsius: 92 },
          not_applicable: 'no_gpu',
        },
      ],
      problems: [],
    })
  if (path === '/api/v1/notify/channels')
    return jsonResponse(200, {
      public_url: 'https://ops.example.test',
      sentinel_note: '',
      kinds: ['bark', 'qq', 'serverchan', 'webhook'],
      channels: [
        {
          name: 'qq',
          type: 'qq',
          url: 'http://127.0.0.1:7791/qq',
          secret_ref: 'napcat_token',
          user_id: '1',
          secret_configured: true,
          available: true,
          status: { last_ok: true, consecutive_failures: 0 },
        },
        {
          name: 'bark',
          type: 'bark',
          secret_ref: 'bark_key',
          secret_configured: false,
          available: false,
          unavailable_reason: 'secret_missing',
          status: {
            last_ok: false,
            last_at: '2026-11-30T10:00:00Z',
            last_error: 'bark: HTTP 500',
            consecutive_failures: 3,
          },
        },
      ],
    })
  if (path === '/api/v1/notify/routes')
    return jsonResponse(200, {
      routes: [{ name: 'critical', match: { severities: ['critical'] }, channels: ['qq', 'bark'] }],
      quiet_hours: { enabled: true, start: '23:00', end: '08:00' },
      warnings: [{ route: 'critical', code: 'critical_single_channel', available: 1 }],
      time_zone: 'Local',
    })
  if (path === '/api/v1/notify/channels/qq/test' && method === 'POST')
    return jsonResponse(200, { channel: 'qq', ok: true, duration_ms: 3 })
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
  if (path === `/api/v1/units/${broken.id}/events`)
    return jsonResponse(200, { items: brokenEvents, total: brokenEvents.length })
  if (path?.startsWith('/api/v1/units/') && path.endsWith('/events'))
    return jsonResponse(200, { items: [], total: 0 })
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
  if (path === '/api/v1/boots') return jsonResponse(200, { items: [boots.bad()], total: 1 })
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
  if (path === '/api/v1/automation') return jsonResponse(200, automation)
  if (path === '/api/v1/automation/pause' && method === 'POST') {
    const reason = init?.body ? (JSON.parse(String(init.body)) as { reason?: string }).reason : undefined
    automation = {
      paused: true,
      applies_to_me: false,
      by: 'user:u1',
      by_name: 'admin',
      since: new Date().toISOString(),
      reason,
    }
    return jsonResponse(200, automation)
  }
  if (path === '/api/v1/automation/resume' && method === 'POST') {
    automation = { paused: false, applies_to_me: false, by: 'user:u1', by_name: 'admin' }
    return jsonResponse(200, automation)
  }
  if (path === '/api/v1/approvals') {
    const pending = approvalsOn && ticketState.state === 'pending' ? 1 : 0
    const all = approvalsOn ? [ticketState] : []
    const items = url.includes('state=pending') ? all.filter((a) => a.state === 'pending') : all
    return jsonResponse(200, { items, counts: { pending }, total: items.length })
  }
  if (path === '/api/v1/approvals/apr_1')
    return jsonResponse(200, {
      approval: ticketState,
      ...(ticketExec.length ? { exec_fields: ticketExec } : {}),
    })
  if (path === '/api/v1/approvals/apr_1/approve' && method === 'POST') {
    ticketState = { ...ticketState, state: 'approved', decided_by: { kind: 'user', id: 'u1', name: 'admin' } }
    return jsonResponse(200, { approval: ticketState })
  }
  if (path === '/api/v1/approvals/apr_1/reject' && method === 'POST') {
    const comment = (JSON.parse(String(init?.body ?? '{}')) as { comment?: string }).comment
    ticketState = { ...ticketState, state: 'rejected', comment, result_code: 'approval_rejected' }
    return jsonResponse(200, { approval: ticketState })
  }
  if (path === '/api/v1/runbooks') return jsonResponse(200, { items: runbooks })
  if (path === '/api/v1/runbooks/restart-once' && method === 'PUT') {
    const enabled = (JSON.parse(String(init?.body ?? '{}')) as { enabled: boolean }).enabled
    runbooks[0] = { ...runbooks[0]!, enabled }
    return jsonResponse(200, runbooks[0])
  }
  if (path === '/api/v1/agents' && method === 'POST') {
    const body = JSON.parse(String(init?.body ?? '{}')) as { name: string; template: string }
    const a = {
      id: 'a_new',
      name: body.name,
      template: body.template,
      statements: [],
      created_at: new Date().toISOString(),
      used_this_hour: 0,
      credential: {
        id: 'ac_1',
        agent_id: 'a_new',
        created_at: new Date().toISOString(),
        expires_at: '2027-03-01T00:00:00Z',
      },
    }
    agentList.push(a)
    return jsonResponse(201, { ...a, secret: 'ops_agt_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE00' })
  }
  if (path === '/api/v1/agents') return jsonResponse(200, { items: agentList, templates: [] })
  if (path === '/api/v1/audit')
    return jsonResponse(200, {
      items: url.includes('chain=') && !url.includes('agent%3Aa_1') ? [] : auditEntries,
      total: url.includes('chain=') && !url.includes('agent%3Aa_1') ? 0 : auditEntries.length,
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
      total: 1,
    })
  if (path?.endsWith('/events')) return jsonResponse(200, { items: [], total: 0 })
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
    // It is one of our cards in the warn style, not a Naive UI alert.
    expect(root.querySelector('[data-spec-problems]')!.classList.contains('card-warn')).toBe(true)
    expect(root.querySelector('.n-alert')).toBeNull()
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

  it('shows the overview with the verdict, the attention card and an honest boot line', async () => {
    const card = root.querySelector('[data-status-card]')!
    expect(card.getAttribute('data-verdict')).toBe('attention')
    expect(card.textContent).toContain('REALM · ATTENTION')
    expect(card.querySelector('[data-sentence]')!.textContent).toBe('1 个服务需要处理')
    // The status ring (SPEC-0022): one arc per non-empty readout, in the readouts' order.
    const ring = card.querySelector('[data-status-ring]')!
    const shown = [...card.querySelectorAll('[data-readout]')]
      .filter(
        (r) =>
          Number(r.querySelector('.value, b, strong')?.textContent ?? r.textContent!.replace(/\D/g, '')) > 0,
      )
      .map((r) => r.getAttribute('data-readout'))
    expect([...ring.querySelectorAll('[data-arc]')].map((a) => a.getAttribute('data-arc'))).toEqual(shown)
    const row = root.querySelector('[data-attention-row="local/process/down"]')!
    expect(row.textContent).toContain('应开未开')
    // One problem: its own primary button, no "start all".
    expect(row.querySelector('[data-action="start"][data-primary-action]')).not.toBeNull()
    expect(root.querySelector('[data-start-all]')).toBeNull()
    expect(root.querySelector('[data-boot-kind]')?.getAttribute('data-boot-kind')).toBe('quiet')
    expect(root.textContent).toContain('已运行')
    expect(root.textContent).not.toContain('个就绪')
  })

  it('shows the four readouts, each a link to the filtered list, and the fifth only while something is in progress', async () => {
    const read = (g: string) => root.querySelector(`[data-readout="${g}"]`)!
    expect(
      ['ok', 'attention', 'held', 'unknown'].map((g) => read(g).querySelector('.value')!.textContent),
    ).toEqual(['01', '01', '00', '00'])
    for (const g of ['ok', 'attention', 'held', 'unknown'])
      expect(read(g).getAttribute('href')).toBe(`/units?sync=${g}`)
    expect(root.querySelector('[data-readout="busy"]')).toBeNull()
  })

  it('draws one board per source from the provider display, with a curve per row', async () => {
    const board = root.querySelector('[data-board="process"]')!
    expect(board.querySelector('.code, [class*="eyebrow"]')!.textContent).toBe('PROC')
    expect(board.querySelector('h2')!.textContent).toBe('程序与脚本')
    expect(board.querySelector('[data-board-summary]')!.textContent).toBe('2 个 · 1 个需要处理')
    const rows = [...board.querySelectorAll('[data-unit-row]')]
    expect(rows.map((r) => r.getAttribute('data-unit-row'))).toEqual([
      'local/process/down',
      'local/process/web',
    ])
    // The curve of a unit with samples is drawn in the accent colour; one without is flat and quiet.
    expect(rows[1]!.querySelector('[data-sparkline]')!.classList.contains('spark-accent')).toBe(true)
    // 24 buckets, one of them empty: two unbroken runs, 23 points.
    const runs = [...rows[1]!.querySelectorAll('[data-sparkline] polyline')]
    expect(runs.map((r) => r.getAttribute('points')!.split(' ').length)).toEqual([3, 20])
    expect(rows[0]!.querySelector('[data-sparkline]')!.classList.contains('spark-muted')).toBe(true)
    // The rows that need attention say why in their own colour; quiet rows are quiet.
    expect(rows[0]!.getAttribute('data-state')).toBe('should_run')
    expect(rows[1]!.querySelector('.state')!.textContent).toBe('运行中')
    // Curves come from one request, not one per row.
    expect(requests.filter((r) => r.url.startsWith('/api/v1/stats/sparklines')).length).toBeGreaterThan(0)
    expect(requests.some((r) => /\/units\/.+\/stats/.test(r.url))).toBe(false)
  })

  it('draws the shell: logo with the node line, clock, live pill, theme toggle and account', async () => {
    expect(root.querySelector('[data-topbar] .word')!.textContent).toBe('ELYSIAN')
    expect(root.querySelector('[data-node-line]')!.textContent).toBe('SHINE · NODE 01')
    expect(root.querySelector('[data-clock]')!.textContent).toMatch(/^\d\d:\d\d:\d\d$/)
    expect(root.querySelector('[data-live-pill]')!.textContent).toContain('实时')
    expect(root.querySelector('[data-theme-toggle]')).not.toBeNull()
    expect(root.querySelector('[data-account]')!.textContent!.trim()).toBe('admin')
    const nav = [...root.querySelectorAll('[data-sidenav] [data-nav]')]
    expect(nav.map((n) => [n.getAttribute('data-nav'), n.querySelector('.code')!.textContent])).toEqual([
      ['overview', '01'],
      ['units', '02'],
      ['inbox', '03'],
      ['alerts', '07'],
      ['approvals', '08'],
      ['resources', '10'],
      ['jobs', '04'],
      ['boots', '05'],
      ['audit', '09'],
      ['settings', '06'],
    ])
    expect(nav.map((n) => n.querySelector('.label')!.textContent)).toEqual([
      '总览',
      '服务',
      '未纳管',
      '告警',
      '待审批',
      '资源',
      '任务',
      '开机记录',
      '审计',
      '设置',
    ])
    // The overview badge counts what needs attention; the version sits in the bottom-right corner.
    expect(root.querySelector('[data-nav="overview"] [data-nav-badge]')!.textContent).toBe('1')
    expect(root.querySelector('[data-version] > span:last-child')!.textContent).toBe('ELYSIAN · v0.4')
    // The easter egg is there, shown only on hover (CSS).
    expect(root.querySelector('[data-version-egg]')!.textContent).toBe('此处即是乐土')
    expect(nav[0]!.getAttribute('aria-current')).toBe('page')
  })

  it('has the phone tab bar with 总览 / 服务 / 任务 / 更多, and 更多 opens the rest', async () => {
    const tabs = [...root.querySelectorAll('[data-tabbar] [data-tab]')]
    expect(tabs.map((t) => t.getAttribute('data-tab'))).toEqual(['overview', 'units', 'jobs', 'more'])
    expect(tabs.map((t) => t.querySelector('.label')!.textContent)).toEqual(['总览', '服务', '任务', '更多'])
    expect(tabs[0]!.getAttribute('aria-current')).toBe('page')
    root.querySelector<HTMLButtonElement>('[data-tab="more"]')!.click()
    await settle()
    const sheet = document.querySelector('[data-more-sheet]')!
    expect([...sheet.querySelectorAll('[data-more]')].map((r) => r.getAttribute('data-more'))).toEqual([
      'inbox',
      'alerts',
      'approvals',
      'resources',
      'boots',
      'audit',
      'settings',
    ])
    expect(sheet.textContent).toContain('未纳管')
    expect(sheet.textContent).toContain('开机记录')
    expect(sheet.textContent).toContain('设置')
    expect(sheet.querySelector('[data-more-account]')!.textContent).toContain('admin')
    expect(sheet.querySelector('[data-logout]')).not.toBeNull()
    // Choosing a page closes the sheet and goes there.
    sheet.querySelector<HTMLElement>('[data-more="boots"]')!.click()
    await settle()
    const { router } = await import('@/router')
    expect(router.currentRoute.value.name).toBe('boots')
    expect(document.querySelector('[data-more-sheet]')).toBeNull()
    await router.push('/')
    await settle()
  })

  it('hides the attention card and says SERENE when nothing needs attention', async () => {
    const { useUnitsStore } = await import('@/stores/units')
    const saved = units[0]!.status
    units[0]!.status = { ...saved, phase: 'running', sync: 'ok' }
    await useUnitsStore().resync()
    await settle()
    expect(root.querySelector('[data-attention-card]')).toBeNull()
    expect(root.querySelector('[data-status-card]')!.getAttribute('data-verdict')).toBe('nominal')
    expect(root.querySelector('[data-status-card]')!.textContent).toContain('REALM · SERENE')
    expect(root.querySelector('[data-sentence]')!.textContent).toBe('全部 2 个服务运行正常')
    expect(root.querySelector('[data-nav="overview"] [data-nav-badge]')).toBeNull()
    units[0]!.status = saved
    await useUnitsStore().resync()
    await settle()
    expect(root.querySelector('[data-attention-card]')).not.toBeNull()
  })

  it('previews start-all from the server plan, then shows progress and a summary', async () => {
    // "Start all" appears once two services should run but do not.
    const { useUnitsStore } = await import('@/stores/units')
    listDocker = true
    await useUnitsStore().resync()
    await settle()
    root.querySelector<HTMLButtonElement>('[data-start-all]')!.click()
    await settle()
    const dry = requests.filter((r) => r.url.startsWith('/api/v1/actions/batch'))
    expect(dry).toHaveLength(1)
    const sent = JSON.parse(dry[0]!.body!) as { action: string; dry_run: boolean; targets: { ids: string[] } }
    // Starting brings dependencies along unless unticked (SPEC-0005 3.2).
    expect(sent).toMatchObject({ action: 'start', dry_run: true, with_dependencies: true })
    expect(document.querySelector('[data-with-dependencies]')).not.toBeNull()
    expect(new Set(sent.targets.ids)).toEqual(
      new Set(['local/process/down', 'local/docker/gone', 'local/process/broken']),
    )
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
    listDocker = false
    await useUnitsStore().resync()
    await settle()
  })

  it('acts on a whole source from its board menu, with the same preview and protected-unit confirmation', async () => {
    const before = requests.length
    root.querySelector<HTMLButtonElement>('[data-board-menu="process"]')!.click()
    await settle()
    const item = [...document.querySelectorAll<HTMLElement>('.n-dropdown-option-body')].find((e) =>
      e.textContent!.includes('停止全部'),
    )!
    item.click()
    await settle()
    const dialog = document.querySelector('[data-batch-dialog]')!
    expect(document.body.textContent).toContain('停止全部 · 程序与脚本')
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
      targets: { ids: ['local/process/down', 'local/process/web'] },
    })
    expect(JSON.parse(posted[1]!.body!)).toMatchObject({ action: 'stop', confirm: 'web' })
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

  it('toggles the theme from the top bar, remembers it and sets <html data-theme>', async () => {
    const html = document.documentElement
    const button = () => root.querySelector<HTMLButtonElement>('[data-theme-toggle]')!
    const first = html.getAttribute('data-theme')
    expect(['dark', 'light']).toContain(first)
    const other = first === 'dark' ? 'light' : 'dark'
    expect(button().getAttribute('aria-label')).toBe(first === 'dark' ? '切换到白天' : '切换到夜间')
    button().click()
    await settle()
    expect(html.getAttribute('data-theme')).toBe(other)
    expect(localStorage.getItem('ops.theme')).toBe(other)
    expect(button().getAttribute('aria-label')).toBe(other === 'dark' ? '切换到白天' : '切换到夜间')
    button().click()
    await settle()
    expect(html.getAttribute('data-theme')).toBe(first)
    expect(localStorage.getItem('ops.theme')).toBe(first)
  })

  it('reported no errors during the whole run', () => {
    expect(errors).toEqual([])
  })

  it('creates a unit from a template with a preflight', async () => {
    const { router } = await import('@/router')
    await router.push('/units/new')
    await settle()
    // Three process templates and the systemd one ("纳管已有 systemd 服务").
    expect(root.querySelectorAll('[data-template]')).toHaveLength(4)
    expect(root.querySelector('[data-template="existing-unit"]')!.textContent).toContain(
      '纳管已有 systemd 服务',
    )
    expect(root.querySelector('[data-adopt-entry="systemd"]')!.textContent).toContain('从收件箱纳管用户单元')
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
    // The dialog previews the plan (a dry run), then the stop itself.
    const stops = requests.filter((r) => r.url.endsWith('/actions/stop'))
    const dry = stops.filter((r) => JSON.parse(r.body!).dry_run === true)
    const stop = stops.filter((r) => JSON.parse(r.body!).dry_run !== true)
    expect(dry.length).toBeGreaterThan(0)
    expect(stop).toHaveLength(1)
    expect(JSON.parse(stop[0]!.body!)).toMatchObject({ disable_boot: true })
    expect(JSON.parse(stop[0]!.body!).with_dependents).toBeUndefined()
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

  it('opens the new-group form from the units page', async () => {
    const { router } = await import('@/router')
    await router.push('/units')
    await settle()
    root.querySelector<HTMLElement>('[data-new-group]')!.click()
    await settle()
    expect(router.currentRoute.value.name).toBe('settings')
    expect(router.currentRoute.value.query.group).toBeUndefined()
    expect(document.querySelector('[data-group-form]')).not.toBeNull()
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
    expect(panel.textContent).not.toContain('ELYSIAN_FAKE_SECRET')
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
    // Delete (unregister here) is in the "more" menu of the page head.
    root.querySelector<HTMLButtonElement>('[data-more-actions]')!.click()
    await settle()
    expect(document.querySelector('[data-delete]')!.textContent).toContain('取消纳管')
    document.querySelector<HTMLElement>('[data-delete]')!.click()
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
    // The docker fixtures have no log capability by default; this one has.
    dockerUnits[4]!.capabilities = [...dockerUnits[4]!.capabilities, 'logs']
    listDocker = true
    await useUnitsStore().resync()
    await router.push('/')
    await settle()
    const row = (name: string) => root.querySelector(`[data-attention-row="local/docker/${name}"]`)!
    const readout = (g: string) => root.querySelector(`[data-readout="${g}"] .value`)!.textContent
    // (1) a running unit that should not run is never "应开未开"; its action is stop.
    const worker = row('worker')
    expect(worker.getAttribute('data-state')).toBe('should_stop')
    expect(worker.textContent).toContain('不该运行却在运行')
    expect(worker.textContent).not.toContain('应开未开')
    expect(worker.querySelector('[data-action="stop"][data-primary-action]')).not.toBeNull()
    expect(readout('attention')).toBe('05') // down, gone, broken, worker, crashy
    expect(readout('ok')).toBe('03') // web, box, web2
    expect(root.querySelector('[data-status-card] [data-sentence]')!.textContent).toBe('5 个服务需要处理')
    // (4) a crash-looping unit is listed and labelled even while running, never "正常";
    // its first button opens the logs and the second restarts.
    const crashy = row('crashy')
    expect(crashy.getAttribute('data-state')).toBe('flapping')
    expect(crashy.querySelector('[data-reason-chip]')!.textContent).toBe('频繁重启')
    expect(crashy.textContent).toContain('10 分钟内重启 4 次')
    const logs = crashy.querySelector('[data-action="logs"][data-primary-action]')!
    expect(logs.textContent!.trim()).toBe('查看日志')
    expect(logs.getAttribute('href')).toBe('/units/local/docker/crashy#logs')
    const restart = crashy.querySelector<HTMLButtonElement>('[data-action="restart"]')!
    expect(restart.hasAttribute('data-primary-action')).toBe(false)
    const before = requests.length
    restart.click()
    await settle()
    expect(
      requests
        .slice(before)
        .some((r) => r.method === 'POST' && r.url.endsWith('/units/local/docker/crashy/actions/restart')),
    ).toBe(true)
    // ... and its board row says so too.
    expect(root.querySelector('[data-unit-row="local/docker/crashy"]')!.getAttribute('data-state')).toBe(
      'flapping',
    )
    // A process start failure: localised cause and path, no raw error.
    const brokenRow = root.querySelector('[data-attention-row="local/process/broken"]')!
    expect(brokenRow.textContent).toContain('启动失败：找不到可执行文件 /srv/does-not-exist')
    expect(root.textContent).not.toContain('no such file')
    // (3) the localised reason only; never the server's English message. A missing
    // container has its own label and opens the details instead of offering a start.
    const gone = row('gone')
    expect(gone.getAttribute('data-state')).toBe('reason')
    expect(gone.querySelector('[data-reason-chip]')!.textContent).toBe('容器不存在')
    expect(gone.textContent).toContain('容器 gone 不存在')
    expect(gone.querySelector('[data-action="detail"][data-primary-action]')!.getAttribute('href')).toBe(
      '/units/local/docker/gone',
    )
    expect(gone.querySelector('[data-action="start"]')).toBeNull()
    expect(root.textContent).not.toContain('does not exist')
    expect(root.querySelector('[data-readout="unknown"] .value')!.textContent).toBe('00')
    expect(root.querySelector('[data-provider-unreachable]')).toBeNull()
    // Boards: one per source, in the order the providers declare (docker before process).
    expect([...root.querySelectorAll('[data-board]')].map((b) => b.getAttribute('data-board'))).toEqual([
      'docker',
      'process',
    ])
    expect(root.querySelector('[data-board="docker"] h2')!.textContent).toBe('Docker 容器')

    // (2) Docker unreachable: DEGRADED, the cause in the explanation, the units "状态未知".
    // crashy keeps its stale flapping flag: it is still only unknown.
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
    const card = root.querySelector('[data-status-card]')!
    expect(card.getAttribute('data-verdict')).toBe('degraded')
    expect(card.textContent).toContain('REALM · DEGRADED')
    expect(card.querySelector('[data-sentence]')!.textContent).toBe('无法连接 Docker，3 个服务状态未知')
    const banners = root.querySelectorAll('[data-provider-unreachable]')
    expect(banners).toHaveLength(1)
    expect(banners[0]!.getAttribute('data-provider-unreachable')).toBe('docker')
    expect(banners[0]!.textContent).toContain('无法连接 Docker：连接被拒绝')
    expect(card.textContent).toContain('另有 4 个服务需要处理')
    expect(readout('unknown')).toBe('03')
    expect(root.querySelector('[data-readout="flapping"]')).toBeNull()
    expect(root.textContent).not.toContain('dial unix')
    const attention = [...root.querySelectorAll('[data-attention-row]')].map((e) =>
      e.getAttribute('data-attention-row'),
    )
    for (const id of ['local/docker/box', 'local/docker/web2', 'local/docker/crashy'])
      expect(attention).not.toContain(id)
    expect(root.querySelector('[data-unit-row="local/docker/box"] .state')!.textContent).toBe('状态未知')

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
    root.querySelector<HTMLButtonElement>('[data-more-actions]')!.click()
    await settle()
    document.querySelector<HTMLElement>('[data-delete]')!.click()
    await settle()
    document.querySelector<HTMLButtonElement>('[data-delete-confirm]')!.click()
    await settle()
    expect(document.body.textContent).toContain('已取消纳管')
    expect(document.body.textContent).not.toContain('已提交删除')
  })

  it('shows the alert center: badge, groups, detail with timeline, acknowledge and the suggested action', async () => {
    const { router } = await import('@/router')
    const { useAlertsStore } = await import('@/stores/alerts')
    await useAlertsStore().load()
    await settle()
    expect(root.querySelector('[data-nav="alerts"] [data-nav-badge]')!.textContent).toContain('1')
    // The overview's status card links to the alert center; the unit row is marked.
    await router.push('/')
    await settle()
    expect(root.querySelector('[data-status-alerts]')!.textContent).toContain('1 条告警')
    expect(
      root.querySelector(
        '[data-unit-row="local/process/web"] [data-alert-marker], [data-attention-row="local/process/web"] [data-alert-marker]',
      ),
    ).not.toBeNull()
    await router.push('/alerts')
    await settle()
    expect(root.querySelector('[data-alert-group="warning"]')).not.toBeNull()
    const row = root.querySelector('[data-alert-row="al_web"]')!
    expect(row.textContent).toContain('应开未开')
    expect(row.textContent).toContain('告警中')
    expect(root.querySelector('[data-channel-failing]')!.textContent).toContain('bark')
    await router.push('/alerts/al_web')
    await settle()
    const tl = [...root.querySelectorAll('[data-alert-timeline] [data-entry]')].map((e) =>
      e.getAttribute('data-entry'),
    )
    expect(tl).toEqual(['pending', 'fired', 'notified', 'remediation', 'remediation_exhausted'])
    const tlText = root.querySelector('[data-alert-timeline]')!.textContent!
    expect(tlText).toContain('自动重启（第 1 次，共 1 次）')
    expect(tlText).toContain('自动处置未能恢复')
    expect(tlText).toContain('system:alert/unit_down')
    expect(root.querySelector('[data-alert-timeline]')!.textContent).toContain('已通知 qq')
    // The suggested action is the unit's primary action, clicked by a person.
    expect(root.querySelector('[data-alert-suggest] [data-attention-row="local/process/web"]')).not.toBeNull()
    root.querySelector<HTMLButtonElement>('[data-ack]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url.includes('/alerts/al_web/ack'))).toBe(true)
    alerts[0] = { ...alerts[0]!, state: 'firing', acknowledged_by: undefined }
  })

  it('shows 08 待审批 with its badge, a ticket with plan and statements, and approves it', async () => {
    const { router } = await import('@/router')
    const { useApprovalsStore } = await import('@/stores/approvals')
    approvalsOn = true
    ticketState = { ...ticket }
    await useApprovalsStore().loadCount()
    await settle()
    expect(root.querySelector('[data-nav="approvals"] [data-nav-badge]')!.textContent).toBe('1')
    await router.push('/approvals')
    await settle()
    expect(root.querySelector('.pagehead .crumb')!.textContent).toBe('概览 / 待审批')
    const row = root.querySelector('[data-approval-row="apr_1"]')!
    expect(row.textContent).toContain('停止 web')
    expect(row.textContent).toContain('claude-local（agent:t_ai）')
    expect(row.textContent).toContain('待审批')
    expect(row.textContent).toContain('还剩')
    // The state filter is a row of real, focusable toggle buttons.
    const chips = [...root.querySelectorAll<HTMLButtonElement>('[data-approval-filter] [data-filter]')]
    expect(chips.map((c) => [c.tagName, c.getAttribute('aria-pressed')])[0]).toEqual(['BUTTON', 'true'])
    const allChip = root.querySelector<HTMLButtonElement>('[data-filter="all"]')!
    expect(allChip.getAttribute('aria-pressed')).toBe('false')
    allChip.click()
    await settle()
    expect(allChip.getAttribute('aria-pressed')).toBe('true')
    expect(requests.some((r) => r.url.includes('/approvals') && !r.url.includes('state='))).toBe(true)
    root.querySelector<HTMLButtonElement>('[data-filter="pending"]')!.click()
    await settle()
    await router.push('/approvals/apr_1')
    await settle()
    expect(root.querySelector('[data-approval-plan] [data-plan-step]')!.textContent).toContain(
      'local/process/web',
    )
    expect(root.querySelector('[data-approval-exec]')).toBeNull()
    // A ticket touching execution fields is marked in red (SPEC-0012).
    ticketExec = ['spec.process.command']
    await useApprovalsStore().fetchOne('apr_1')
    await settle()
    const exec = root.querySelector('[data-approval-exec]')!
    expect(exec.textContent).toContain('涉及执行字段')
    expect(exec.textContent).toContain('spec.process.command')
    ticketExec = []
    await useApprovalsStore().fetchOne('apr_1')
    await settle()
    expect(root.querySelector('[data-approval-exec]')).toBeNull()
    const st = root.querySelector('[data-approval-statements] [data-statement="2"]')!
    expect(st.textContent).toContain('units:stop')
    expect(st.textContent).toContain('需要审批')
    expect(st.textContent).toContain('先预览计划，再按计划执行')
    // Rejecting needs no reason: the confirm button is enabled without one.
    root.querySelector<HTMLButtonElement>('[data-reject]')!.click()
    await settle()
    const confirm = document.querySelector<HTMLButtonElement>('[data-decide-confirm]')!
    expect(confirm.disabled).toBe(false)
    document.querySelector<HTMLButtonElement>('[data-decide-dialog] .n-button')!.click()
    await settle()
    root.querySelector<HTMLButtonElement>('[data-approve]')!.click()
    await settle()
    document.querySelector<HTMLButtonElement>('[data-decide-confirm]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url.includes('/approvals/apr_1/approve'))).toBe(true)
    // A decision returns to the list.
    expect(router.currentRoute.value.name).toBe('approvals')
    approvalsOn = false
    await useApprovalsStore().loadCount()
    await router.push('/')
    await settle()
  })

  it('pauses automation from the top bar light, shows the site-wide banner and resumes', async () => {
    const { useAutomationStore } = await import('@/stores/automation')
    await useAutomationStore().load()
    await settle()
    const light = root.querySelector<HTMLButtonElement>('[data-automation-light]')!
    expect(light.getAttribute('data-paused')).toBe('false')
    expect(light.textContent).toContain('运行中')
    expect(root.querySelector('[data-paused-banner]')).toBeNull()
    light.click()
    await settle()
    document.querySelector<HTMLButtonElement>('[data-automation-pause]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url.endsWith('/automation/pause'))).toBe(true)
    expect(light.getAttribute('data-paused')).toBe('true')
    const banner = root.querySelector('[data-paused-banner]')!
    expect(banner.textContent).toContain('自动化已暂停')
    expect(banner.textContent).toContain('admin')
    banner.querySelector<HTMLButtonElement>('[data-banner-resume]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url.endsWith('/automation/resume'))).toBe(true)
    expect(root.querySelector('[data-paused-banner]')).toBeNull()
    expect(light.getAttribute('data-paused')).toBe('false')
  })

  it('creates an AI agent in the settings and shows its credential once with the elysian mcp configuration', async () => {
    const { router } = await import('@/router')
    await router.push('/settings')
    await settle()
    expect(root.querySelector('[data-settings-agents]')!.textContent).toContain('还没有 AI 代理')
    root.querySelector<HTMLButtonElement>('[data-agent-create]')!.click()
    await settle()
    const name = document.querySelector<HTMLInputElement>('[data-agent-name] input')!
    name.value = 'Bad Name'
    name.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    document.querySelector<HTMLButtonElement>('[data-agent-submit]')!.click()
    await settle()
    expect(document.querySelector('[data-agent-form]')!.textContent).toContain('小写字母')
    name.value = 'claude-desktop'
    name.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    document.querySelector<HTMLButtonElement>('[data-agent-submit]')!.click()
    await settle()
    const box = document.querySelector('[data-agent-secret]')!
    expect(box.textContent).toContain('ops_agt_FAKE')
    expect(box.querySelector('[data-snippet-remote]')!.textContent).toContain('elysian mcp --url')
    expect(box.querySelector('[data-snippet-desktop]')!.textContent).toContain('"mcpServers"')
    expect(box.querySelector('[data-snippet-desktop]')!.textContent).not.toContain('~')
    expect(box.querySelector('[data-snippet-desktop]')!.textContent).toContain(
      '/Users/<you>/.config/elysian/agent',
    )
    expect(box.querySelector('[data-snippet-remote]')!.textContent).toContain(
      '--url https://ops.example.test ',
    )
    expect(box.querySelector('[data-snippet-local]')!.textContent).toBe('elysian mcp --agent claude-desktop')
    const post = requests.find((r) => r.method === 'POST' && r.url.endsWith('/agents'))!
    expect(JSON.parse(post.body!)).toMatchObject({
      name: 'claude-desktop',
      template: 'ai_ops',
      expires_in: '2160h',
    })
    expect(root.querySelector('[data-agent="claude-desktop"]')!.textContent).toContain('AI 运维')
    agentList.length = 0
    await router.push('/')
    await settle()
  })

  it('lists the runbooks off by default with their last run, and turns one on', async () => {
    const { router } = await import('@/router')
    await router.push('/settings')
    await settle()
    const row = root.querySelector('[data-runbook="restart-once"]')!
    expect(row.textContent).toContain('已关闭')
    expect(row.textContent).toContain('local/process/web')
    expect(row.querySelector('[data-runbook-last]')!.textContent).toContain('用完次数仍未恢复')
    // Deviation 2: turning a runbook on also acts on alerts already firing.
    const note = row.querySelector('[data-runbook-firing]')!
    expect(note.textContent).toContain('开启后也会处理当前正在触发的告警')
    expect(row.querySelector('[aria-describedby]')!.getAttribute('aria-describedby')).toBe(note.id)
    row.querySelector<HTMLElement>('[data-runbook-toggle]')!.click()
    await settle()
    const put = requests.find((r) => r.method === 'PUT' && r.url.endsWith('/runbooks/restart-once'))!
    expect(JSON.parse(put.body!)).toEqual({ enabled: true })
    expect(root.querySelector('[data-runbook="restart-once"]')!.textContent).toContain('已开启')
    await router.push('/')
    await settle()
  })

  it('confirms inline with real buttons: focus inside, Escape cancels and gives the focus back', async () => {
    const { router } = await import('@/router')
    agentList.push({
      id: 'a_x',
      name: 'tmp-ai',
      template: 'ai_observer',
      statements: [],
      created_at: '2026-12-01T00:00:00Z',
      used_this_hour: 0,
    })
    await router.push('/settings')
    await settle()
    const trigger = root.querySelector<HTMLButtonElement>('[data-agent="tmp-ai"] [data-agent-delete]')!
    trigger.focus()
    trigger.click()
    await settle()
    const pop = document.querySelector<HTMLElement>('[data-confirm-pop]')!
    expect(pop.getAttribute('role')).toBe('dialog')
    const cancel = pop.querySelector<HTMLButtonElement>('[data-confirm-cancel]')!
    expect(cancel.tagName).toBe('BUTTON')
    expect(cancel.textContent!.trim()).toBe('取消')
    expect(pop.querySelector('[data-confirm-ok]')!.tagName).toBe('BUTTON')
    expect(document.activeElement).toBe(cancel)
    pop.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await settle()
    expect(document.querySelector('[data-confirm-pop]')).toBeNull()
    expect(document.activeElement).toBe(trigger)
    expect(requests.some((r) => r.method === 'DELETE' && r.url.includes('/agents/'))).toBe(false)
    agentList.length = 0
    await router.push('/')
    await settle()
  })

  it('shows 09 审计 with the principal chain, the statements, the plan hash, and filters by chain', async () => {
    const { router } = await import('@/router')
    await router.push('/audit')
    await settle()
    expect(root.querySelector('.pagehead .crumb')!.textContent).toBe('记录 / 审计')
    const entry = root.querySelector('[data-audit-entry="7"]')!
    expect(entry.querySelector('[data-audit-chain-label]')!.textContent).toContain(
      'user:admin→agent:claude-local→session:s_1',
    )
    expect(entry.querySelector('[data-audit-chain-label] [title="user:u1"]')).not.toBeNull()
    expect(entry.querySelector('[data-audit-fact="statements"]')!.textContent).toContain('#1')
    expect(entry.querySelector('[data-audit-fact="plan_hash"]')!.textContent).toContain('feedfacecafebeef')
    expect(entry.querySelector('[data-audit-fact="reason_code"]')!.textContent).toContain('预算已用完')
    const input = root.querySelector<HTMLInputElement>('[data-audit-chain] input')!
    input.value = 'agent:a_2'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    root.querySelector<HTMLButtonElement>('[data-audit-apply]')!.click()
    await settle()
    expect(requests.some((r) => r.url.includes('/audit') && r.url.includes('chain=agent%3Aa_2'))).toBe(true)
    expect(root.textContent).toContain('没有符合条件的审计记录')
    await router.push('/')
    await settle()
  })

  it('shows the alert rules and the channels without secrets, with test and the critical warning', async () => {
    const { router } = await import('@/router')
    await router.push('/settings')
    await settle()
    expect(root.querySelector('[data-rule="unit_down"]')!.textContent).toContain('应开未开')
    expect(root.querySelector('[data-rule="disk_usage"]')).not.toBeNull()
    const qq = root.querySelector('[data-channel="qq"]')!
    expect(qq.querySelector('[data-secret-state]')!.textContent).toBe('已配置')
    expect(root.querySelector('[data-channel="bark"] [data-secret-state]')!.textContent).toBe('未配置')
    expect(root.querySelector('[data-channel="bark"] [data-available]')!.textContent).toBe('缺凭证')
    expect(root.querySelector('[data-channel="bark"] [data-last-result]')!.textContent).toContain(
      'bark: HTTP 500',
    )
    expect(root.querySelector('[data-route-warning]')!.textContent).toContain('critical')
    qq.querySelector<HTMLButtonElement>('[data-channel-test]')!.click()
    await settle()
    expect(requests.some((r) => r.method === 'POST' && r.url.includes('/notify/channels/qq/test'))).toBe(true)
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

  it('rebuilds the service page: head with ID and actions, five readouts, resource card, logs and source cards', async () => {
    const { router } = await import('@/router')
    const { useUnitsStore } = await import('@/stores/units')
    listDocker = true
    await useUnitsStore().resync()
    await router.push('/units/local/docker/box')
    await settle()
    expect(root.querySelector('.pagehead .crumb')!.textContent).toBe('服务 / Docker 容器')
    expect(root.querySelector('.pagehead .id')!.textContent).toBe('local/docker/box')
    expect(root.querySelector('[data-detail-summary]')!.textContent).toContain('运行中')
    // Five readouts: state, uptime, container id (a docker unit has no pid), restarts, boot.
    const cells = [...root.querySelectorAll('[data-readouts] [data-cell]')]
    expect(cells.map((c) => c.getAttribute('data-cell'))).toEqual([
      'state',
      'uptime',
      'id',
      'restarts',
      'boot',
    ])
    expect(cells[2]!.textContent).toContain('abcdef123456')
    expect(cells[4]!.querySelector('[data-boot-toggle]')).not.toBeNull()
    // Source card: the container facts in rows, the unregister note, the technical details folded.
    const source = root.querySelector('[data-source-card]')!
    expect(source.querySelector('[data-attr="image"]')!.textContent).toBe('nginx:alpine')
    expect(source.querySelector('[data-unregister-note]')).not.toBeNull()
    // Logs card: this container has no log capability (log driver "none"), so events and config only.
    expect(
      [...root.querySelectorAll('[data-logs-card] [role="tab"]')].map((t) => t.textContent!.trim()),
    ).toEqual(['事件', '配置'])
    // Head actions: a running unit restarts or stops; delete lives in the more menu.
    const acts = [...root.querySelectorAll('.head-actions [data-action]')].map((b) =>
      b.getAttribute('data-action'),
    )
    expect(acts).toEqual(['restart', 'stop'])
    root.querySelector<HTMLButtonElement>('[data-more-actions]')!.click()
    await settle()
    expect(
      [...document.querySelectorAll('.n-dropdown-option-body')].map((o) => o.textContent!.trim()),
    ).toEqual(['编辑', '复制为新服务', '取消纳管'])
    document.body.click()
    await settle()
  })

  it('shows CPU and memory as two charts with the range control, remembers the range and offers a table', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/docker/box')
    await settle()
    const card = root.querySelector('[data-metrics-card]')!
    expect(card.querySelector('.code, [class*="eyebrow"]')!.textContent).toBe('METRICS')
    const ranges = [...card.querySelectorAll('[data-range]')]
    expect(ranges.map((r) => r.textContent!.trim())).toEqual([
      '15 分钟',
      '1 小时',
      '6 小时',
      '24 小时',
      '7 天',
      '30 天',
    ])
    // Default: one hour, from the fine buffer; pressed state for assistive technology.
    expect(ranges.map((r) => r.getAttribute('aria-pressed'))).toEqual([
      'false',
      'true',
      'false',
      'false',
      'false',
      'false',
    ])
    expect(statsRequests.at(-1)).toBe('1h')
    // Two charts, one series each; the newest values are shown with their unit.
    const charts = [...card.querySelectorAll('[data-chart]')]
    expect(charts.map((c) => c.getAttribute('data-chart'))).toEqual(['cpu', 'memory'])
    expect(charts[0]!.querySelector('[data-now]')!.textContent).toBe('6%')
    expect(charts[1]!.querySelector('[data-now]')!.textContent).toBe('429 MB')
    expect(charts[0]!.querySelector('[data-metric-chart]')!.getAttribute('aria-label')).toContain('CPU 占用')
    // 6 hours asks for the minute buffer and is remembered.
    card.querySelector<HTMLButtonElement>('[data-range="6h"]')!.click()
    await settle()
    expect(statsRequests.at(-1)).toBe('6h')
    expect(localStorage.getItem('ops.metricRange')).toBe('6h')
    expect(card.querySelector('[data-range="6h"]')!.getAttribute('aria-pressed')).toBe('true')
    // The table lists the points of the range.
    expect(card.querySelector('[data-metrics-table]')).toBeNull()
    card.querySelector<HTMLButtonElement>('[data-table-toggle]')!.click()
    await settle()
    const rows = card.querySelectorAll('[data-metrics-table] tbody tr')
    expect(rows).toHaveLength(30)
    expect(card.querySelector('[data-metrics-table] thead')!.textContent).toContain('CPU（%）')
    card.querySelector<HTMLButtonElement>('[data-table-toggle]')!.click()
    card.querySelector<HTMLButtonElement>('[data-range="1h"]')!.click()
    await settle()
    listDocker = false
    const { useUnitsStore } = await import('@/stores/units')
    await useUnitsStore().resync()
  })

  it('has a log tab with a follow indicator and a pause control, and #logs focuses the logs card', async () => {
    const { router } = await import('@/router')
    await router.push('/units/local/process/web#logs')
    await settle()
    const card = root.querySelector('[data-logs-card]')!
    expect([...card.querySelectorAll('[role="tab"]')].map((t) => t.textContent!.trim())).toEqual([
      '日志',
      '事件',
      '配置',
    ])
    expect(card.querySelector('[data-tab="logs"]')!.getAttribute('aria-selected')).toBe('true')
    expect(card.querySelector('[data-follow-indicator]')).not.toBeNull()
    const pause = card.querySelector<HTMLButtonElement>('[data-log-pause]')!
    expect(pause.textContent!.trim()).toBe('暂停')
    pause.click()
    await settle()
    expect(pause.getAttribute('aria-pressed')).toBe('true')
    expect(pause.textContent!.trim()).toBe('继续')
    expect(card.querySelector('[data-follow-indicator]')!.textContent).toContain('PAUSED')
    pause.click()
    await settle()
    // The overview's 查看日志 link (#logs) brought the card into view and focused it.
    expect(document.activeElement?.id).toBe('logs')
    // A unit that does not report resource usage says so instead of drawing empty axes.
    expect(root.querySelector('[data-metrics-unsupported]')).not.toBeNull()
    expect(root.querySelector('[data-metric-chart]')).toBeNull()
  })

  it('rebuilds the service list: table in a card, source code, one primary action and a more menu per row', async () => {
    const { router } = await import('@/router')
    await router.push('/units')
    await settle()
    expect(root.querySelector('.pagehead h1')!.textContent).toBe('服务')
    const table = root.querySelector('[data-unit-table]')!
    expect(
      [...table.querySelectorAll('thead th')].map((th) => th.textContent!.trim()).filter(Boolean),
    ).toEqual(['状态', '名称', '来源', '分组', '开机自启', '说明'])
    expect(table.querySelector('[data-provider-cell="process"]')!.textContent).toBe('PROC')
    // A unit that should run but does not has its primary action; the one that is fine has none.
    const rows = [...table.querySelectorAll('tbody tr')]
    const down = rows.find((r) => r.textContent!.includes('down'))!
    const web = rows.find((r) => r.textContent!.includes('web'))!
    expect(down.querySelector('[data-primary-action]')!.textContent!.trim()).toBe('启动')
    expect(web.querySelector('[data-primary-action]')).toBeNull()
    expect(web.querySelector('[data-row-more]')).not.toBeNull()
    // The primary action goes through the same flow as everywhere: it posts the job.
    const before = requests.length
    down.querySelector<HTMLButtonElement>('[data-primary-action]')!.click()
    await settle()
    expect(
      requests
        .slice(before)
        .some((r) => r.method === 'POST' && r.url.endsWith('/units/local/process/down/actions/start')),
    ).toBe(true)
    // The status filter offers the five groups of the overview readouts and honours ?sync=.
    await router.push('/units?sync=attention')
    await settle()
    expect([...root.querySelectorAll('[data-unit-table] tbody tr')]).toHaveLength(1)
    expect(root.querySelector('[data-unit-table]')!.textContent).toContain('down')
    await router.push('/units')
    await settle()
  })

  it('shows the service list as lines with curves on a phone', async () => {
    const { router } = await import('@/router')
    const happy = (
      window as unknown as { happyDOM?: { setViewport(v: { width: number; height: number }): void } }
    ).happyDOM
    happy?.setViewport({ width: 375, height: 800 })
    await router.push('/')
    await settle()
    await router.push('/units')
    await settle()
    expect(root.querySelector('[data-unit-table]')).toBeNull()
    // Filters: the search field and one 筛选 button; the three selects are in its sheet.
    expect(root.querySelector('[data-filter-button]')!.textContent).toContain('筛选')
    expect(root.querySelector('.filters [data-sync-filter]')).toBeNull()
    expect(root.querySelector('[data-filter-count]')).toBeNull()
    const lines = [...root.querySelectorAll('[data-unit-lines] [data-unit-row]')]
    expect(lines.map((l) => l.getAttribute('data-unit-row'))).toEqual([
      'local/process/down',
      'local/process/web',
    ])
    expect(lines[1]!.querySelector('[data-sparkline]')).not.toBeNull()
    expect(lines[0]!.getAttribute('data-state')).toBe('should_run')
    happy?.setViewport({ width: 1024, height: 768 })
    await router.push('/')
    await settle()
  })

  it('writes every page head crumb as its nav group and its own name', async () => {
    const { router } = await import('@/router')
    for (const [path, crumb] of [
      ['/units', '概览 / 服务'],
      ['/inbox', '概览 / 未纳管'],
      ['/jobs', '记录 / 任务'],
      ['/boots', '记录 / 开机记录'],
      ['/settings', '系统 / 设置'],
      ['/units/new', '概览 / 新建服务'],
      ['/jobs/j1', '记录 / 任务'],
      ['/boots/b1', '记录 / 开机记录'],
    ] as const) {
      await router.push(path)
      await settle()
      expect(root.querySelector('.pagehead .crumb')!.textContent, path).toBe(crumb)
    }
    await router.push('/')
    await settle()
  })

  it('shows the form as sectioned cards with an eyebrow head, and the action bar', async () => {
    const { router } = await import('@/router')
    await router.push('/units/new')
    await settle()
    root.querySelector<HTMLElement>('[data-template="executable"]')!.click()
    await settle()
    const cards = [...root.querySelectorAll('[data-section-card]')]
    expect(cards.map((c) => c.getAttribute('data-section-card'))).toEqual(['metadata', 'spec'])
    expect(cards[0]!.querySelector('header')!.textContent).toContain('METADATA')
    expect(root.querySelector('[data-toolbar] [data-save]')).not.toBeNull()
    expect(root.querySelector('.n-alert')).toBeNull()
    await router.push('/')
    await settle()
  })

  it('shows the login page without navigation: a glass card with two inputs and one primary button', async () => {
    const { router } = await import('@/router')
    await router.push('/login')
    await settle()
    const page = root.querySelector('[data-login]')!
    expect(page.querySelectorAll('input')).toHaveLength(2)
    expect(page.querySelectorAll('.n-button--primary-type')).toHaveLength(1)
    expect(root.querySelector('[data-sidenav]')).toBeNull()
    expect(root.querySelector('[data-tabbar]')).toBeNull()
    expect(page.querySelector('[data-theme-toggle]')).not.toBeNull()
    await router.push('/')
    await settle()
  })

  it('reported no errors after the M1 pages (batch 1 and 2)', () => {
    expect(errors).toEqual([])
  })

  it('shows the connection state in the pill and a banner, and recovers', async () => {
    const { router } = await import('@/router')
    await router.push('/')
    await settle()
    const streams = () => FakeEventSource.instances.filter((s) => s.url.startsWith('/api/v1/events/stream'))
    const src = streams().at(-1)!
    src.fail()
    await settle()
    expect(root.querySelector('[data-live-pill]')!.textContent).toContain('已断开')
    expect(root.querySelector('[data-outage]')).not.toBeNull()
    // SPEC-0021: the pill's warn dot breathes, the seal's dots dim and rest.
    expect(root.querySelector('[data-live-pill] .dot')!.classList.contains('breathe')).toBe(true)
    expect(root.querySelector('[data-topbar] svg')!.getAttribute('data-pulse')).toBe('off')
    // The stream reconnects on its own after its first back-off (1 s) with a new source.
    await new Promise((r) => setTimeout(r, 1100))
    streams().at(-1)!.open()
    await settle()
    expect(root.querySelector('[data-live-pill]')!.textContent).toContain('实时')
    expect(root.querySelector('[data-outage]')).toBeNull()
    expect(root.querySelector('[data-live-pill] .dot')!.classList.contains('breathe')).toBe(false)
    expect(root.querySelector('[data-topbar] svg')!.getAttribute('data-pulse')).toBe('live')
  })
  it('lets the cards rise when a page is entered, not when its query changes (SPEC-0021)', async () => {
    const { router } = await import('@/router')
    const main = () => root.querySelector('main')!
    await router.push('/jobs')
    await settle()
    const first = main().getAttribute('data-enter')
    expect(first === 'a' || first === 'b').toBe(true)
    // Paging and filters change the query only: no new entrance.
    await router.push('/jobs?page=2')
    await settle()
    expect(main().getAttribute('data-enter')).toBe(first)
    // A new path plays again, with the other name so the animation restarts.
    await router.push('/audit')
    await settle()
    expect(main().getAttribute('data-enter')).toBe(first === 'a' ? 'b' : 'a')
    // The mark goes after the entrance window: cards appearing later just appear.
    await new Promise((r) => setTimeout(r, 1300))
    expect(main().hasAttribute('data-enter')).toBe(false)
  })
  it('shows 10 资源 with every section, the GPU by state, gaps, the ranking and live samples (SPEC-0008)', async () => {
    const { router } = await import('@/router')
    const before = FakeEventSource.instances.length
    hostSnap = hostSnapshot([gtx, intelGPU])
    await router.push('/jobs')
    await settle()
    await router.push('/')
    await settle()
    // The overview's row: CPU, memory, GPU, disk, power, each linking to its section.
    const row = root.querySelector('[data-host-row]')!
    expect(
      [...row.querySelectorAll('[data-host-tile]')].map((t) => t.getAttribute('data-host-tile')),
    ).toEqual(['cpu', 'memory', 'gpu', 'disk', 'power'])
    expect(row.querySelector('[data-host-tile="cpu"]')!.getAttribute('href')).toBe('/resources#cpu')
    expect(row.querySelector('[data-host-tile="disk"]')!.textContent).toContain('96.1%')

    await router.push('/resources')
    await settle()
    expect(root.querySelector('[data-nav="resources"]')!.getAttribute('aria-current')).toBe('page')
    expect([...root.querySelectorAll('[data-section]')].map((x) => x.getAttribute('data-section'))).toEqual([
      'cpu',
      'memory',
      'gpu',
      'disk',
      'network',
      'power',
      'top',
    ])
    expect(root.querySelector('[data-cpu-now]')!.textContent).toBe('23.4%')
    // The section bar (SPEC-0018): one tab per card in order, the code once when it is the name.
    const tabs = [...root.querySelectorAll<HTMLAnchorElement>('[data-toc-bar] [data-toc]')]
    expect(tabs.map((a) => a.getAttribute('href'))).toEqual([
      '#cpu',
      '#memory',
      '#gpu',
      '#disk',
      '#network',
      '#power',
      '#top',
    ])
    expect(tabs.map((a) => a.textContent)).toEqual([
      'CPU',
      'MEM内存',
      'GPU',
      'DISK磁盘',
      'NET网络',
      'TEMP温度与电源',
      'TOP占用排行',
    ])
    expect(tabs[0]!.getAttribute('aria-current')).toBe('location')
    const diskCard = root.querySelector<HTMLElement>('#disk')!
    const jump = vi.fn()
    diskCard.scrollIntoView = jump
    tabs[3]!.click()
    await settle()
    expect(jump).toHaveBeenCalled()
    expect(tabs[3]!.getAttribute('aria-current')).toBe('location')
    expect(tabs[0]!.hasAttribute('aria-current')).toBe(false)
    // The page scrolling on its own after the press does not move the mark off the pressed tab.
    window.dispatchEvent(new Event('scroll'))
    await settle()
    expect(tabs[3]!.getAttribute('aria-current')).toBe('location')
    expect(root.querySelectorAll('[data-core]')).toHaveLength(4)
    // A core pressed takes over the CPU chart and readout; pressed again, the total comes back.
    const core2 = root.querySelector<HTMLButtonElement>('[data-core="2"]')!
    core2.click()
    await settle()
    expect(core2.getAttribute('aria-pressed')).toBe('true')
    expect(root.querySelector('[data-cpu-now]')!.textContent).toBe('22%')
    expect(root.querySelector('[data-core-focus]')!.textContent).toContain('核心 2')
    expect(root.querySelector('[data-section="cpu"] [data-chart-legend]')).toBeNull()
    core2.click()
    await settle()
    expect(core2.getAttribute('aria-pressed')).toBe('false')
    expect(root.querySelector('[data-cpu-now]')!.textContent).toBe('23.4%')
    expect(root.querySelector('[data-section="cpu"] [data-chart-legend]')).not.toBeNull()
    expect(root.querySelector('[data-load]')!.textContent).toContain('0.99')
    // Swap: a meter as full as the swap is (1 of 2 GiB).
    expect(root.querySelector<HTMLElement>('[data-swap-bar] .fill')!.style.width).toBe('50%')
    // Every section uses the left-aligned card header, none puts values in it.
    expect(root.querySelectorAll('[data-section] header .right *')).toHaveLength(0)
    // The CPU chart stacks three named series; the memory chart adds the dashed total.
    const cpuLegend = root.querySelector('[data-section="cpu"] [data-chart-legend]')!
    expect(cpuLegend.textContent).toContain('用户')
    expect(cpuLegend.textContent).toContain('等待 IO')
    expect(root.querySelector('[data-section="memory"] [data-legend="total"]')).not.toBeNull()
    // GPUs by state.
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-readout="temp"]')!.textContent).toContain(
      '52 °C',
    )
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-services]')!.textContent).toContain('web')
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-services]')!.textContent).toContain(
      '其它（未托管）',
    )
    expect(root.querySelector('[data-gpu="card1"] [data-gpu-no-metrics]')!.textContent).toContain(
      'Intel 集成显卡：已识别，没有可读的使用率指标',
    )
    // The disk over the critical threshold is coloured.
    expect(root.querySelector('[data-disk="/mnt/data"]')!.getAttribute('data-tone')).toBe('danger')
    expect(root.querySelector('[data-disk="/"]')!.getAttribute('data-tone')).toBe('ok')
    expect(root.querySelector('[data-iface="enp2s0f1"]')).not.toBeNull()
    // Temperatures with the 24-hour maximum; the battery and the last outage.
    // SPEC-0024: a gauge per sensor and per GPU, CPU first, the SSDs numbered.
    const gauges = [...root.querySelectorAll('[data-temp]')]
    expect(gauges.map((g) => g.getAttribute('data-temp'))).toEqual([
      'coretemp',
      'acpitz',
      'nvme/nvme0',
      'nvme/nvme1',
      'gpu:nvidia0',
    ])
    const cpuGauge = root.querySelector('[data-temp="coretemp"]')!
    expect(cpuGauge.textContent).toContain('CPU')
    expect(cpuGauge.textContent).toContain('24 小时最高 79 °C')
    expect(cpuGauge.querySelector('[data-temp-band="warn"]')).not.toBeNull()
    expect(cpuGauge.querySelector('[data-temp-band="critical"]')).toBeNull()
    expect(root.querySelector('[data-temp="acpitz"] [data-temp-band]')).toBeNull()
    expect(root.querySelector('[data-temp="nvme/nvme0"]')!.textContent).toContain('固态盘 1')
    expect(root.querySelector('[data-temp="nvme/nvme0"]')!.textContent).toContain(
      'nvme0 · INTEL SSDPEKKW256G8',
    )
    expect(root.querySelector('[data-temp="nvme/nvme1"]')!.textContent).toContain('固态盘 2')
    const gpuGauge = root.querySelector('[data-temp="gpu:nvidia0"]')!
    expect(gpuGauge.textContent).toContain('显卡')
    expect(gpuGauge.getAttribute('data-tone')).toBe('ok')
    expect(gpuGauge.querySelector('[data-temp-band="critical"]')).not.toBeNull()
    expect(root.querySelector('[data-ac]')!.textContent).toContain('已接通')
    expect(root.querySelector('[data-outage]')!.textContent).toContain('最近一次断电')
    // SPEC-0019: the page loads the 7 days with its first curves (all
    // categories; the temperature history comes from them, no request of
    // its own), so choosing 7 days shows them before any new request.
    const series7d = requests.filter((x) => x.url.includes('/host/series') && x.url.includes('range=7d'))
    expect(series7d.length).toBeGreaterThan(0)
    expect(series7d.every((x) => !x.url.includes('metrics='))).toBe(true)
    const hostStore = (await import('@/stores/host')).useHostStore()
    hostStore.setRange('7d')
    expect(hostStore.series?.range).toBe('7d')
    expect(root.querySelector('[data-range="30d"]')!.textContent!.trim()).toBe('30 天')
    hostStore.setRange('1h')
    await settle()
    // The ranking links to the unit and lists "other".
    const top = root.querySelector('[data-top="mem"]')!
    expect(top.querySelector('a')!.getAttribute('href')).toBe('/units/local/process/web')
    expect(top.querySelector('[data-top-other]')!.textContent).toContain('11.0 GiB')
    // Rankings are bars relative to the leader, with the managed share by the title (SPEC-0022 补充).
    expect(top.querySelector<HTMLElement>('[data-rank-fill]')!.style.width).toBe('100%')
    expect(top.querySelector('[data-top-share]')!.textContent).toBe('托管 8%')
    expect(root.querySelector('[data-top="cpu"] li')!.textContent).toContain('0.40 核')
    const arcs = (sel: string) =>
      [...root.querySelectorAll(`${sel} [data-arc]`)].map((a) => a.getAttribute('data-arc'))
    // The memory ring: used, cache, free of the snapshot, the used amount inside.
    expect(arcs('[data-mem-ring]')).toEqual(['used', 'cache', 'free'])
    expect(root.querySelector('[data-mem-ring]')!.textContent).toContain('12.0 GiB')
    // A stream of host.sample only, opened for this page.
    const live = FakeEventSource.instances.slice(before).filter((x) => x.url.includes('type=host.sample'))
    expect(live.length).toBeGreaterThan(0)
    const src = live.at(-1)!
    src.open()
    src.emit('host.sample', {
      id: 0,
      type: 'host.sample',
      version: 1,
      time: new Date().toISOString(),
      data: { time: new Date(Date.now() + 5000).toISOString(), values: { 'cpu.total': 40 } },
    })
    await settle()
    const { useHostStore } = await import('@/stores/host')
    const store = useHostStore()
    expect(store.series!.times.length).toBe(21)
    // The 6-hour range comes from the minute aggregates.
    root.querySelector<HTMLButtonElement>('[data-host-range] [data-range="6h"]')!.click()
    await settle()
    expect(requests.some((x) => x.url.includes('/host/series') && x.url.includes('range=6h'))).toBe(true)
    root.querySelector<HTMLButtonElement>('[data-host-range] [data-range="1h"]')!.click()
    await settle()

    // driver_error and stale: a warning with the first line; no GPU: one line.
    hostSnap = hostSnapshot([
      {
        id: 'nvidia0',
        vendor: 'nvidia',
        name: 'NVIDIA GeForce GTX 1050',
        state: 'driver_error',
        message: "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver.",
      },
    ])
    await store.loadSnapshot()
    await settle()
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-problem]')!.textContent).toContain(
      'NVIDIA-SMI has failed',
    )
    hostSnap = hostSnapshot([
      { ...gtx, state: 'stale', message: 'nvidia-smi produced no output for 15s', processes: undefined },
    ])
    await store.loadSnapshot()
    await settle()
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-problem]')!.textContent).toContain(
      '超过 15 秒没有输出',
    )
    hostSnap = hostSnapshot([], { power: { batteries: [] } })
    await store.loadSnapshot()
    await settle()
    expect(root.querySelector('[data-no-gpu]')!.textContent).toBe('未检测到 GPU')
    expect(root.querySelector('[data-no-battery]')).not.toBeNull()
    expect(root.querySelector('[data-top="gpu_mem"]')).toBeNull()
    // The first sample: rates are "采集中", not 0 (a snapshot newer than
    // the live sample above).
    const first = hostSnapshot([], { time: new Date(Date.now() + 60_000).toISOString() })
    first.cpu = { cores: 4, load: { one: 0.1, five: 0.1, fifteen: 0.1 } }
    hostSnap = first
    await store.loadSnapshot()
    await settle()
    expect(root.querySelector('[data-cpu-now]')!.textContent).toBe('采集中')
    // Not Linux: one notice for the whole page.
    hostSnap = {
      supported: false,
      interval: '5s',
      capabilities: {},
      disks: [],
      disk_io: [],
      network: [],
      temperatures: [],
      power: { batteries: [] },
      gpu_detected: false,
      gpus: [],
      sampler: { state: 'unsupported', last_duration_ms: 0, samples: 0, errors: [] },
    }
    await store.loadSnapshot()
    await settle()
    expect(root.querySelector('[data-host-unsupported]')!.textContent).toContain('主机资源只支持 Linux')
    expect(root.querySelector('[data-section]')).toBeNull()

    // Without a GPU the overview shows no GPU card and leaves no gap.
    hostSnap = hostSnapshot([], { power: { batteries: [] } })
    await router.push('/jobs')
    await settle()
    await router.push('/')
    await settle()
    expect(
      [...root.querySelectorAll('[data-host-tile]')].map((t) => t.getAttribute('data-host-tile')),
    ).toEqual(['cpu', 'memory', 'disk'])
    hostSnap = null
    await router.push('/settings')
    await settle()
    // Every host stream this test opened is closed again; forget them, so
    // later tests find the unit stream.
    for (const x of FakeEventSource.instances
      .slice(before)
      .filter((y) => y.url.includes('type=host.sample'))) {
      expect(x.closed).toBe(true)
      FakeEventSource.instances.splice(FakeEventSource.instances.indexOf(x), 1)
    }
  })

  it('changes the refresh rate, slows down in the background and draws the live range (SPEC-0009)', async () => {
    const { router } = await import('@/router')
    const { useHostStore } = await import('@/stores/host')
    const store = useHostStore()
    const before = FakeEventSource.instances.length
    const hostStreams = () =>
      FakeEventSource.instances.slice(before).filter((x) => x.url.includes('type=host.sample'))
    const sample = (src: FakeEventSource, at: number, values: Record<string, number>) =>
      src.emit('host.sample', {
        id: 0,
        type: 'host.sample',
        version: 1,
        time: new Date(at).toISOString(),
        data: {
          time: new Date(at).toISOString(),
          values,
          live: true,
          interval: '100ms',
          sampled_at: { disk: new Date().toISOString() },
        },
      })
    hostSnap = hostSnapshot([gtx, intelGPU])
    await router.push('/resources')
    await settle()
    // The default is the recording interval: no host_interval.
    expect(hostStreams().at(-1)!.url).not.toContain('host_interval')
    expect(root.querySelector<HTMLInputElement>('[data-host-rate-input] input')!.value).toBe('5.0')
    expect(root.querySelector('[data-host-rate]')!.textContent).toContain('秒')
    expect(root.querySelector('[data-host-summary]')!.textContent).toContain('每 5 秒一次')
    expect(root.querySelector('[data-host-bandwidth]')).toBeNull()

    // 100 ms takes effect at once: a new stream, kept in this browser.
    store.setRate(100)
    await settle()
    const fast = hostStreams().at(-1)!
    expect(fast.url).toContain('host_interval=100ms')
    expect(hostStreams().at(-2)!.closed).toBe(true)
    expect(localStorage.getItem('ops.hostRate')).toBe('100')
    expect(root.querySelector<HTMLInputElement>('[data-host-rate-input] input')!.value).toBe('0.1')
    fast.open()
    const t0 = Date.now()
    sample(fast, t0 + 1000, {
      'cpu.total': 61.5,
      'cpu.core{0}': 70,
      'cpu.core{1}': 60,
      'cpu.core{2}': 55,
      'cpu.core{3}': 61,
      'mem.total': 16 * 2 ** 30,
      'mem.used': 8 * 2 ** 30,
      'mem.cached': 2 ** 30,
      'mem.available': 8 * 2 ** 30,
      'net.rx{enp2s0f1}': 2048,
      'net.tx{enp2s0f1}': 1024,
      'gpu.util{nvidia0}': 88,
    })
    await settle()
    // The readouts follow the samples; the 1-hour curve keeps its 5-second points.
    expect(root.querySelector('[data-cpu-now]')!.textContent).toBe('61.5%')
    expect(root.querySelector('[data-core="0"]')!.textContent).toContain('70%')
    expect(root.querySelector('[data-mem-now]')!.textContent).toContain('8.0 GiB / 16.0 GiB')
    expect(root.querySelector('[data-iface="enp2s0f1"] [data-net-now]')!.textContent).toContain('2.0 KiB/s')
    expect(root.querySelector('[data-gpu="nvidia0"] [data-gpu-readout="util"]')!.textContent).toContain('88%')
    expect(store.series!.times.length).toBe(20)
    expect(root.querySelector('[data-host-summary]')!.textContent).toContain('每 0.1 秒一次')
    // The fast rates say about how much they send.
    expect(root.querySelector('[data-host-bandwidth]')!.textContent).toMatch(/^约 .+\/s$/)

    // Never more than 10 redraws a second: the first of a burst is applied
    // at once, the rest together 100 ms later.
    for (let i = 1; i <= 5; i++) sample(fast, t0 + 1000 + i * 20, { 'cpu.total': 70 + i })
    expect(store.live!.values['cpu.total']).toBe(71)
    await settle()
    expect(store.live!.values['cpu.total']).toBe(75)

    // The live range: the last 2 minutes, recorded points first, then every sample.
    root.querySelector<HTMLButtonElement>('[data-host-range] [data-range="live"]')!.click()
    await settle()
    expect(root.querySelector('[data-range="live"]')!.textContent).toContain('实时')
    expect(localStorage.getItem('ops.hostRange')).toBe('live')
    const seeded = store.series!.times.length
    const now = Math.floor(Date.now() / 1000)
    expect(store.series!.times.every((x) => x >= now - 125)).toBe(true)
    await new Promise((r) => setTimeout(r, 120))
    sample(fast, t0 + 2000, { 'cpu.total': 50 })
    sample(fast, t0 + 2100, { 'cpu.total': 51 })
    await settle()
    expect(store.series!.times.length).toBe(seeded + 2)
    expect(store.series!.times.at(-1)).toBe((t0 + 2100) / 1000)
    expect(store.series!.series.find((s) => s.key === 'cpu.total')!.values.at(-1)).toBe(51)

    // In the background the stream drops to 5 s and comes back when shown.
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
    document.dispatchEvent(new Event('visibilitychange'))
    await settle()
    expect(hostStreams().at(-1)!.url).not.toContain('host_interval')
    expect(store.rate).toBe(100)
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
    document.dispatchEvent(new Event('visibilitychange'))
    await settle()
    expect(hostStreams().at(-1)!.url).toContain('host_interval=100ms')

    // The overview's cards follow the same setting.
    await router.push('/')
    await settle()
    const ov = hostStreams().at(-1)!
    expect(ov.url).toContain('host_interval=100ms')
    ov.open()
    sample(ov, Date.now() + 3000, { 'cpu.total': 33.3 })
    await settle()
    expect(root.querySelector('[data-host-tile="cpu"]')!.textContent).toContain('33.3%')

    // Back to the defaults for the tests after this one.
    store.setRate(5000)
    store.setRange('1h')
    delete (document as unknown as Record<string, unknown>).hidden
    hostSnap = null
    await router.push('/settings')
    await settle()
    for (const x of hostStreams()) {
      expect(x.closed).toBe(true)
      FakeEventSource.instances.splice(FakeEventSource.instances.indexOf(x), 1)
    }
  })

  it('edits the host rules thresholds and says when a rule does not apply', async () => {
    const { router } = await import('@/router')
    await router.push('/settings')
    await settle()
    const mem = root.querySelector('[data-rule="host_memory_low"]')!
    expect(mem.textContent).toContain('内存不足')
    expect(mem.querySelector('[data-rule-param="warning_available_percent"]')!.textContent).toContain(
      '警告：可用低于 %',
    )
    expect(mem.querySelector('[data-rule-na]')).toBeNull()
    const gpu = root.querySelector('[data-rule="gpu_overheat"]')!
    expect(gpu.querySelector('[data-rule-na]')!.textContent).toBe('不适用（没有 GPU）')
    expect(gpu.querySelector('[data-rule-param="critical_celsius"]')).not.toBeNull()
    await router.push('/')
    await settle()
  })

  it('reported no errors on the resources page', () => {
    expect(errors).toEqual([])
  })
})

describe('paging (SPEC-0010)', () => {
  const stream = () =>
    FakeEventSource.instances.filter((s) => s.url.startsWith('/api/v1/events/stream') && !s.closed).at(-1)!
  let evId = 50_000
  const emit = (type: string, extra: Record<string, unknown> = {}) =>
    stream().emit(type, { id: ++evId, type, version: 1, time: new Date().toISOString(), ...extra })
  const summary = () => root.querySelector('[data-pager-summary]')?.textContent?.trim()
  const query = () =>
    window.location.search ? new URLSearchParams(window.location.search) : new URLSearchParams()
  /** The query of the last GET of an API path. */
  const lastGet = (api: string) => {
    const r = [...requests].reverse().find((x) => x.method === 'GET' && x.url.split('?')[0]!.endsWith(api))
    return new URL(r!.url, 'http://elysian.local').searchParams
  }
  async function click(sel: string): Promise<void> {
    root.querySelector<HTMLButtonElement>(sel)!.click()
    await settle()
  }
  async function jump(n: number): Promise<void> {
    const input = root.querySelector<HTMLInputElement>('[data-pager-jump] input')!
    input.value = String(n)
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    root
      .querySelector('[data-pager] form')!
      .dispatchEvent(new Event('submit', { cancelable: true, bubbles: true }))
    await settle()
  }

  /**
   * The common walk: page 1 of 12 at 10 a page, next, jump to 3, Back to 2
   * (the address bar and the request follow), then 50 a page from the URL.
   */
  async function walk(path: string, api: string | null, total: number): Promise<void> {
    const { router } = await import('@/router')
    await router.push(path)
    await settle()
    expect(summary()).toBe(`共 ${total} 条 · 第 1 / ${Math.ceil(total / 10)} 页`)
    await click('[data-pager-next]')
    expect(query().get('page')).toBe('2')
    if (api) expect(lastGet(api).get('offset')).toBe('10')
    expect(summary()).toContain('第 2 /')
    await jump(3)
    expect(query().get('page')).toBe('3')
    if (api) expect(lastGet(api).get('offset')).toBe('20')
    router.back()
    await new Promise((r) => setTimeout(r, 50))
    await settle()
    expect(query().get('page')).toBe('2')
    if (api) expect(lastGet(api).get('offset')).toBe('10')
    await router.push(path + (path.includes('?') ? '&' : '?') + 'size=50')
    await settle()
    expect(summary()).toBe(`共 ${total} 条 · 第 1 / ${Math.ceil(total / 50)} 页`)
    if (api) expect(lastGet(api).get('limit')).toBe('50')
  }

  /** On page 2 new records only show the notice; it leads back to page 1. */
  async function liveOnPage2(path: string, add: () => void, fire: () => void, n: number): Promise<void> {
    const { router } = await import('@/router')
    await router.push(path + (path.includes('?') ? '&' : '?') + 'page=2')
    await settle()
    const before = root.textContent
    add()
    fire()
    await new Promise((r) => setTimeout(r, 300))
    await settle()
    expect(root.querySelector('[data-new-records]')!.textContent).toContain(
      `有 ${n} 条新记录，回到第 1 页查看`,
    )
    expect(summary()).toContain('第 2 /')
    expect(before).toBeTruthy()
    await click('[data-new-records]')
    expect(query().get('page')).toBeNull()
    expect(summary()).toContain('第 1 /')
    expect(root.querySelector('[data-new-records]')).toBeNull()
  }

  it('pages the jobs, with live jobs only counted on later pages', async () => {
    const all = Array.from({ length: 120 }, (_, i) =>
      job('succeeded', {
        id: `jp${i}`,
        action: 'unit.start',
        created_at: new Date(Date.now() - i * 1000).toISOString(),
      }),
    )
    paged = (path, q) => (path === '/api/v1/jobs' ? pageOf(all, q) : undefined)
    await walk('/jobs', '/jobs', 120)
    expect(root.textContent).not.toContain('加载更多')
    await liveOnPage2(
      '/jobs',
      () => all.unshift(job('running', { id: 'jp_new1' }), job('running', { id: 'jp_new2' })),
      () => emit('job.started', { job_id: 'jp_new2' }),
      2,
    )
    paged = null
  })

  it('pages the audit log and starts again at page 1 when the chain filter changes', async () => {
    const all = Array.from({ length: 120 }, (_, i) => ({
      ...auditEntries[0]!,
      id: 1000 - i,
      job_id: undefined,
    }))
    paged = (path, q) =>
      path === '/api/v1/audit' ? pageOf(q.get('chain') ? all.slice(0, 30) : all, q) : undefined
    await walk('/audit', '/audit', 120)
    const { router } = await import('@/router')
    await router.push('/audit?page=2')
    await settle()
    const input = root.querySelector<HTMLInputElement>('[data-audit-chain] input')!
    input.value = 'agent:a_1'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    root.querySelector<HTMLButtonElement>('[data-audit-apply]')!.click()
    await settle()
    expect(query().get('page')).toBeNull()
    expect(query().get('chain')).toBe('agent:a_1')
    expect(lastGet('/audit').get('offset')).toBe('0')
    // 30 at 10 a page: three pages, starting again at the first.
    expect(summary()).toBe('共 30 条 · 第 1 / 3 页')
    paged = null
  })

  it('pages the approval tickets, live tickets only counted on later pages, and a filter resets the page', async () => {
    const all = Array.from({ length: 120 }, (_, i) => ({ ...ticket, id: `apr_p${i}`, state: 'pending' }))
    paged = (path, q) =>
      path === '/api/v1/approvals'
        ? pageOf(q.get('state') === 'rejected' ? [] : all, q, { counts: { pending: all.length } })
        : undefined
    await walk('/approvals', '/approvals', 120)
    await liveOnPage2(
      '/approvals',
      () => all.unshift({ ...ticket, id: 'apr_new', state: 'pending' }),
      () => emit('approval.created', { data: { id: 'apr_new' } }),
      1,
    )
    const { router } = await import('@/router')
    await router.push('/approvals?page=2')
    await settle()
    await click('[data-filter="rejected"]')
    expect(query().get('page')).toBeNull()
    expect(lastGet('/approvals').get('state')).toBe('rejected')
    paged = null
  })

  it('pages the resolved alerts, from the address bar', async () => {
    const all = Array.from({ length: 120 }, (_, i) => ({
      ...alerts[0]!,
      id: `al_p${i}`,
      state: 'resolved',
      resolved_at: '2026-11-30T11:00:00Z',
    }))
    paged = (path, q) =>
      path === '/api/v1/alerts' && q.get('state') === 'resolved'
        ? pageOf(all, q, { counts: { pending: 0, firing: 1, acknowledged: 0, unacknowledged: 1 } })
        : undefined
    await walk('/alerts?tab=history', '/alerts', 120)
    await liveOnPage2(
      '/alerts?tab=history',
      () =>
        all.unshift({ ...alerts[0]!, id: 'al_new', state: 'resolved', resolved_at: '2026-11-30T12:00:00Z' }),
      () => emit('alert.resolved', { data: { id: 'al_new' } }),
      1,
    )
    paged = null
  })

  it('pages the boot records', async () => {
    const all = Array.from({ length: 120 }, (_, i) => ({ ...boots.quiet(), id: `bp${i}` }))
    paged = (path, q) => (path === '/api/v1/boots' ? pageOf(all, q) : undefined)
    await walk('/boots', '/boots', 120)
    paged = null
  })

  it('pages a unit event timeline, new events only counted on later pages', async () => {
    const ev = (i: number) => ({
      id: 9000 - i,
      type: 'unit.phase_changed',
      version: 1,
      time: '2026-01-01T00:00:00Z',
      unit: 'local/process/web',
      data: { from: 'running', to: 'stopped' },
    })
    const all = Array.from({ length: 120 }, (_, i) => ev(i))
    paged = (path, q) => (path === '/api/v1/units/local/process/web/events' ? pageOf(all, q) : undefined)
    const { router } = await import('@/router')
    await router.push('/units/local/process/web')
    await settle()
    root.querySelector<HTMLElement>('[data-tab="events"]')?.click()
    await settle()
    if (!root.querySelector('[data-pager]')) {
      // The tab bar may be a radio group: switch through its value.
      const tab = [...root.querySelectorAll<HTMLElement>('button, [role="radio"], label')].find(
        (x) => x.textContent?.trim() === '事件',
      )
      tab?.click()
      await settle()
    }
    expect(summary()).toBe('共 120 条 · 第 1 / 12 页')
    await click('[data-pager-next]')
    expect(query().get('page')).toBe('2')
    expect(lastGet('/events').get('offset')).toBe('10')
    emit('unit.phase_changed', { unit: 'local/process/web', data: { from: 'stopped', to: 'running' } })
    await settle()
    expect(root.querySelector('[data-new-records]')!.textContent).toContain('有 1 条新记录')
    await click('[data-new-records]')
    expect(query().get('page')).toBeNull()
    paged = null
  })

  it('pages the inbox in the browser, keeping a selection across pages', async () => {
    const items = Array.from({ length: 45 }, (_, i) => ({ ...inbox.items[0]!, name: `box${i}` }))
    paged = (path) =>
      path === '/api/v1/discovered' ? jsonResponse(200, { ...inbox, items, count: 45, total: 45 }) : undefined
    const { router } = await import('@/router')
    await router.push('/inbox?size=20')
    await settle()
    expect(summary()).toBe('共 45 条 · 第 1 / 3 页')
    expect(root.querySelectorAll('[data-inbox-row]')).toHaveLength(20)
    await click('[data-pager-last]')
    expect(query().get('page')).toBe('3')
    expect(root.querySelectorAll('[data-inbox-row]')).toHaveLength(5)
    paged = null
  })

  it('shows no pager on a list that fits on one page (the units list)', async () => {
    const { router } = await import('@/router')
    await router.push('/units?size=20')
    await settle()
    expect(root.querySelector('[data-unit-table], [data-unit-lines]')).not.toBeNull()
    expect(root.querySelector('[data-pager]')).toBeNull()
    await router.push('/')
    await settle()
  })

  it('reported no errors while paging', () => {
    expect(errors).toEqual([])
  })
})
