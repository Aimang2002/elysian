import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { OpsEvent } from '@/api/types'

import { useUnitsStore } from './units'

interface Timeline {
  items: OpsEvent[]
  nextCursor?: string
  loading: boolean
  error: unknown
}

/** Event timelines of units, newest first, kept current from the stream. */
export const useTimelineStore = defineStore('timeline', () => {
  const byUnit = ref<Record<string, Timeline>>({})
  let subscribed = false

  function ensureLive(): void {
    if (subscribed) return
    subscribed = true
    useUnitsStore().onEvent((ev) => {
      const t = ev.unit ? byUnit.value[ev.unit] : undefined
      if (t && !t.items.some((x) => x.id === ev.id)) t.items = [ev, ...t.items]
    })
  }

  async function load(id: string): Promise<void> {
    ensureLive()
    const t: Timeline = byUnit.value[id] ?? { items: [], loading: false, error: null }
    byUnit.value = { ...byUnit.value, [id]: { ...t, loading: true } }
    try {
      const page = await api.unitEvents(id)
      byUnit.value = {
        ...byUnit.value,
        [id]: { items: page.items, nextCursor: page.next_cursor, loading: false, error: null },
      }
    } catch (e) {
      byUnit.value = { ...byUnit.value, [id]: { ...t, loading: false, error: e } }
    }
  }

  async function loadMore(id: string): Promise<void> {
    const t = byUnit.value[id]
    if (!t?.nextCursor) return
    const page = await api.unitEvents(id, t.nextCursor)
    byUnit.value = {
      ...byUnit.value,
      [id]: { ...t, items: [...t.items, ...page.items], nextCursor: page.next_cursor },
    }
  }

  return { byUnit, load, loadMore }
})
