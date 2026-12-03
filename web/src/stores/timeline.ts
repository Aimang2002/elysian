import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { OpsEvent } from '@/api/types'

import { useUnitsStore } from './units'

interface Timeline {
  items: OpsEvent[]
  /** Events of the unit; the page shown is offset/limit (SPEC-0010). */
  total: number
  offset: number
  limit: number
  /** Events that arrived while a later page was shown. */
  newCount: number
  loading: boolean
  error: unknown
}

/**
 * Event timelines of units, newest first, one page each. New events from
 * the stream go to the top of page 1; on a later page they are only
 * counted, so the page does not move.
 */
export const useTimelineStore = defineStore('timeline', () => {
  const byUnit = ref<Record<string, Timeline>>({})
  let subscribed = false

  function ensureLive(): void {
    if (subscribed) return
    subscribed = true
    useUnitsStore().onEvent((ev) => {
      const t = ev.unit ? byUnit.value[ev.unit] : undefined
      if (!t || t.items.some((x) => x.id === ev.id)) return
      if (t.offset === 0) {
        t.items = [ev, ...t.items].slice(0, t.limit)
        t.total++
      } else t.newCount++
    })
  }

  async function load(id: string, offset = 0, limit = 50): Promise<void> {
    ensureLive()
    const t: Timeline = byUnit.value[id] ?? {
      items: [],
      total: 0,
      offset,
      limit,
      newCount: 0,
      loading: false,
      error: null,
    }
    byUnit.value = { ...byUnit.value, [id]: { ...t, offset, limit, loading: true } }
    try {
      const page = await api.unitEvents(id, { offset, limit })
      byUnit.value = {
        ...byUnit.value,
        [id]: {
          items: page.items,
          total: page.total,
          offset,
          limit,
          newCount: 0,
          loading: false,
          error: null,
        },
      }
    } catch (e) {
      byUnit.value = { ...byUnit.value, [id]: { ...t, offset, limit, loading: false, error: e } }
    }
  }

  return { byUnit, load }
})
