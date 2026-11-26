// The single source of truth for unit state: an initial fetch plus SSE
// increments. Components read from here and never cache server state.
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'

import { api } from '@/api/client'
import { stateOf, type StateKey } from '@/utils/status'
import { buildUrl } from '@/api/http'
import type {
  BootSession,
  Group,
  OpsEvent,
  Overview,
  SpecProblem,
  Sync,
  UnitAction,
  UnitView,
} from '@/api/types'
import { EventStream, type EventSourceFactory, type StreamStatus } from '@/sse/eventStream'

export type EventListener = (ev: OpsEvent) => void

/** Display priority: what needs attention comes first. */
export const syncOrder: Record<Sync, number> = { drifted: 0, converging: 1, unknown: 2, held: 3, ok: 4 }

export interface StoreDeps {
  factory?: EventSourceFactory
  /** Delay before refetching a unit after an event, coalescing bursts. */
  refreshDelay?: number
}

export const useUnitsStore = defineStore('units', () => {
  const units = ref<Record<string, UnitView>>({})
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  const connection = ref<StreamStatus>('idle')
  const boot = ref<BootSession | null>(null)
  const specProblems = ref<SpecProblem[]>([])
  /** Groups as the server orders them (definitions, titles). */
  const serverGroups = ref<Group[]>([])
  /** The manager runs with `ops serve --dev`. */
  const devMode = ref(false)
  const lastSync = ref<number | null>(null)
  const stream = shallowRef<EventStream | null>(null)
  const listeners = new Set<EventListener>()
  const pending = new Map<string, ReturnType<typeof setTimeout>>()
  let refreshDelay = 150

  const list = computed(() =>
    Object.values(units.value).sort((a, b) => {
      const d = syncOrder[a.status.sync] - syncOrder[b.status.sync]
      return d !== 0 ? d : a.id.localeCompare(b.id)
    }),
  )

  /**
   * Counts per shown state (stateOf): drifted counts only "应开未开";
   * should_stop, unknown and flapping have their own, so a flapping unit is
   * never counted as "正常".
   */
  const attention = new Set<StateKey>(['drifted', 'should_stop', 'converging', 'flapping'])

  const counts = computed(() => {
    const c: Record<StateKey, number> & { total: number } = {
      ok: 0,
      converging: 0,
      drifted: 0,
      held: 0,
      should_stop: 0,
      unknown: 0,
      flapping: 0,
      total: 0,
    }
    for (const u of Object.values(units.value)) {
      c[stateOf(u.status)]++
      c.total++
    }
    return c
  })

  /**
   * Units that need attention: drifted, changing or flapping. Units whose
   * provider cannot observe them are only under that provider's banner,
   * whatever their other flags.
   */
  const problems = computed(() =>
    list.value.filter((u) => !u.status.provider_unavailable && attention.has(stateOf(u.status))),
  )

  /** Units whose provider cannot observe them, by provider (one banner each). */
  const unobservable = computed(() => {
    const by = new Map<string, UnitView[]>()
    for (const u of list.value) {
      if (u.status.provider_unavailable)
        by.set(u.unit.spec.provider, [...(by.get(u.unit.spec.provider) ?? []), u])
    }
    return [...by.entries()].map(([provider, items]) => ({ provider, units: items }))
  })

  /**
   * Groups in the server's order (defined by order, then undefined names,
   * then ungrouped) with the live units of each. A group a unit joined
   * since the last fetch is shown before "ungrouped" until the next one.
   */
  const groups = computed(() => {
    const by = new Map<string, UnitView[]>()
    for (const u of list.value) {
      const g = u.unit.metadata.group ?? ''
      by.set(g, [...(by.get(g) ?? []), u])
    }
    const out = serverGroups.value.map((g) => ({
      name: g.name,
      title: g.title ?? '',
      description: g.description ?? '',
      defined: g.defined,
      units: by.get(g.name) ?? [],
    }))
    const known = new Set(out.map((g) => g.name))
    for (const [name, units] of by) {
      if (!known.has(name)) out.push({ name, title: '', description: '', defined: false, units })
    }
    const rank = (g: { name: string }) => (g.name === '' ? 1 : 0)
    return out
      .filter((g) => g.defined || g.units.length > 0)
      .sort((a, b) => rank(a) - rank(b))
      .map((g) => ({
        ...g,
        abnormal: g.units.filter((u) => attention.has(stateOf(u.status))).length,
      }))
  })

  /** True when the state shown may be outdated. */
  const stale = computed(() => connection.value !== 'live')
  /** True when a live connection was lost (shown as a warning banner). */
  const outage = computed(
    () => loaded.value && (connection.value === 'reconnecting' || connection.value === 'idle'),
  )

  function upsert(v: UnitView): void {
    units.value = { ...units.value, [v.id]: v }
  }

  function remove(id: string): void {
    if (!(id in units.value)) return
    const next = { ...units.value }
    delete next[id]
    units.value = next
  }

  function applyOverview(ov: Overview): void {
    boot.value = ov.boot ?? null
    specProblems.value = ov.spec_problems
    serverGroups.value = ov.groups
    devMode.value = ov.dev_mode === true
  }

  let overviewTimer: ReturnType<typeof setTimeout> | null = null
  /** Refetches the overview soon (coalesces bursts of events). */
  function scheduleOverview(): void {
    if (overviewTimer) clearTimeout(overviewTimer)
    overviewTimer = setTimeout(() => {
      overviewTimer = null
      void refreshOverview()
    }, 150)
  }

  async function load(): Promise<void> {
    loading.value = true
    try {
      const [all, ov] = await Promise.all([api.listUnits(), api.overview()])
      const next: Record<string, UnitView> = {}
      for (const u of all) next[u.id] = u
      units.value = next
      applyOverview(ov)
      loaded.value = true
      lastSync.value = Date.now()
      error.value = null
    } catch (e) {
      error.value = e
      throw e
    } finally {
      loading.value = false
    }
  }

  async function refreshOverview(): Promise<void> {
    try {
      applyOverview(await api.overview())
    } catch {
      // The next resync retries.
    }
  }

  async function refreshUnit(id: string): Promise<void> {
    try {
      upsert(await api.getUnit(id))
    } catch (e) {
      if (
        typeof e === 'object' &&
        e !== null &&
        'code' in e &&
        (e as { code: string }).code === 'not_found'
      ) {
        remove(id)
      }
    }
  }

  function scheduleRefresh(id: string): void {
    const t = pending.get(id)
    if (t) clearTimeout(t)
    pending.set(
      id,
      setTimeout(() => {
        pending.delete(id)
        void refreshUnit(id)
      }, refreshDelay),
    )
  }

  /** Applies one event: patch what the payload tells, then refetch. */
  function applyEvent(ev: OpsEvent): void {
    const id = ev.unit
    const data = (ev.data ?? {}) as Record<string, unknown>
    switch (ev.type) {
      case 'unit.spec_changed':
        if (!id) break
        if (data.change === 'removed') remove(id)
        else scheduleRefresh(id)
        // Group membership may have changed.
        scheduleOverview()
        break
      case 'unit.phase_changed':
      case 'unit.health_changed':
      case 'unit.sync_changed': {
        if (!id) break
        const cur = units.value[id]
        if (cur && typeof data.to === 'string') {
          const status = { ...cur.status }
          if (ev.type === 'unit.phase_changed') status.phase = data.to as typeof status.phase
          if (ev.type === 'unit.health_changed') status.health = data.to as typeof status.health
          if (ev.type === 'unit.sync_changed') status.sync = data.to as typeof status.sync
          upsert({ ...cur, status })
        }
        scheduleRefresh(id)
        break
      }
      case 'unit.status_changed':
        if (id) scheduleRefresh(id)
        break
      case 'spec.problems_changed':
        // The payload is the complete new set (possibly empty).
        if (Array.isArray(data.problems)) specProblems.value = data.problems as SpecProblem[]
        else void refreshOverview()
        break
      case 'spec.invalid':
      case 'boot.started':
      case 'boot.updated':
      case 'boot.settled':
      case 'groups.changed':
        scheduleOverview()
        break
    }
    for (const l of listeners) l(ev)
  }

  /** Subscribes to every event (jobs list, timelines). */
  function onEvent(l: EventListener): () => void {
    listeners.add(l)
    return () => listeners.delete(l)
  }

  async function resync(): Promise<void> {
    try {
      await load()
    } catch {
      // error is exposed through `error`
    }
  }

  function connect(deps: StoreDeps = {}): void {
    if (stream.value) return
    if (deps.refreshDelay !== undefined) refreshDelay = deps.refreshDelay
    const s = new EventStream({
      url: buildUrl('/events/stream'),
      ...(deps.factory ? { factory: deps.factory } : {}),
      onEvent: applyEvent,
      onStatus: (st) => (connection.value = st),
      onReset: () => void resync(),
      // After an outage the replay covers missed events, but a full
      // resync also repairs anything the replay could not.
      onOpen: (reconnected) => {
        if (reconnected) void resync()
      },
    })
    stream.value = s
    s.start()
  }

  function disconnect(): void {
    stream.value?.stop()
    stream.value = null
    connection.value = 'idle'
    for (const t of pending.values()) clearTimeout(t)
    pending.clear()
  }

  function reset(): void {
    disconnect()
    units.value = {}
    loaded.value = false
    boot.value = null
    specProblems.value = []
    serverGroups.value = []
    devMode.value = false
  }

  async function act(id: string, action: UnitAction, opts: { reason?: string; setBoot?: boolean } = {}) {
    const job = await api.unitAction(id, action, opts)
    scheduleRefresh(id)
    return job
  }

  return {
    units,
    loaded,
    loading,
    error,
    connection,
    boot,
    devMode,
    refreshOverview,
    specProblems,
    lastSync,
    list,
    counts,
    problems,
    unobservable,
    groups,
    stale,
    outage,
    load,
    refreshUnit,
    applyEvent,
    onEvent,
    connect,
    disconnect,
    reset,
    resync,
    act,
  }
})
