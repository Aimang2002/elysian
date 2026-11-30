import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

import { api } from '@/api/client'
import type { Alert, AlertCounts, ChannelView } from '@/api/types'

import { useUnitsStore } from './units'

const ZERO: AlertCounts = { pending: 0, firing: 0, acknowledged: 0, unacknowledged: 0 }

/**
 * The active alerts (GET /alerts?state=active) and the channels' health.
 * The unacknowledged count is the navigation badge; alert.* and
 * notify.failed events reload (no polling), and so does a reconnected
 * stream. A principal without alerts:read simply sees no alerts.
 */
export const useAlertsStore = defineStore('alerts', () => {
  const active = ref<Alert[]>([])
  const counts = ref<AlertCounts>({ ...ZERO })
  const channels = ref<ChannelView[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  /** Bumped on every alert event, so open pages can reload what they show. */
  const version = ref(0)
  let unsubscribe: (() => void) | null = null
  let stopWatch: (() => void) | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  /** Active, not pending alerts by unit id (the overview's row markers). */
  const byUnit = computed(() => {
    const m = new Map<string, Alert[]>()
    for (const a of active.value) {
      if (!a.unit || a.state === 'pending') continue
      m.set(a.unit, [...(m.get(a.unit) ?? []), a])
    }
    return m
  })
  /** Channels whose deliveries keep failing (the alert center's banner). */
  const failingChannels = computed(() => channels.value.filter((c) => c.status.consecutive_failures >= 2))

  async function load(): Promise<void> {
    loading.value = true
    try {
      const page = await api.listAlerts({ state: 'active', limit: 500 })
      active.value = page.items
      counts.value = page.counts
      error.value = null
      loaded.value = true
    } catch (e) {
      error.value = e
      active.value = []
      counts.value = { ...ZERO }
    } finally {
      loading.value = false
    }
    try {
      channels.value = (await api.getChannels()).channels
    } catch {
      channels.value = []
    }
  }

  function scheduleLoad(delay = 200): void {
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => void load(), delay)
  }

  function watchLive(): void {
    if (unsubscribe) return
    const units = useUnitsStore()
    unsubscribe = units.onEvent((ev) => {
      if (!ev.type.startsWith('alert.') && ev.type !== 'notify.failed') return
      version.value++
      scheduleLoad()
    })
    stopWatch = watch(
      () => units.connection,
      (st, prev) => {
        if (st === 'live' && prev === 'reconnecting') scheduleLoad(0)
      },
    )
  }

  function unwatch(): void {
    unsubscribe?.()
    stopWatch?.()
    unsubscribe = stopWatch = null
    active.value = []
    channels.value = []
    counts.value = { ...ZERO }
    loaded.value = false
  }

  return {
    active,
    counts,
    channels,
    loaded,
    loading,
    error,
    version,
    byUnit,
    failingChannels,
    load,
    scheduleLoad,
    watchLive,
    unwatch,
  }
})
