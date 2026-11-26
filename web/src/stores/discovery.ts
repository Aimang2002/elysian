import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

import { api } from '@/api/client'
import type { DiscoveredList } from '@/api/types'

import { useUnitsStore } from './units'

/**
 * The inbox of unmanaged objects (GET /discovered). The count drives the
 * navigation badge; discovered.changed updates it and reloads the list
 * (no polling). A reconnected event stream reloads too.
 */
export const useDiscoveryStore = defineStore('discovery', () => {
  const inbox = ref<DiscoveredList | null>(null)
  const loading = ref(false)
  const error = ref<unknown>(null)
  let unsubscribe: (() => void) | null = null
  let stopWatch: (() => void) | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  const count = ref(0)
  const items = computed(() => inbox.value?.items ?? [])
  const ignored = computed(() => inbox.value?.ignored ?? [])
  const unavailable = computed(() =>
    (inbox.value?.providers ?? []).filter((p) => !p.available && p.reason_code !== 'not_asked_yet'),
  )

  async function load(): Promise<void> {
    loading.value = true
    try {
      inbox.value = await api.listDiscovered(true)
      count.value = inbox.value.count
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  function scheduleLoad(delay = 150): void {
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => void load(), delay)
  }

  function watchLive(): void {
    if (unsubscribe) return
    const units = useUnitsStore()
    unsubscribe = units.onEvent((ev) => {
      if (ev.type !== 'discovered.changed') return
      const c = (ev.data as Record<string, unknown> | undefined)?.count
      if (typeof c === 'number') count.value = c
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
    inbox.value = null
    count.value = 0
  }

  return { inbox, loading, error, count, items, ignored, unavailable, load, scheduleLoad, watchLive, unwatch }
})
