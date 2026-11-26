import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { StatsSample } from '@/api/types'
import type { ChartRange } from '@/ui/chart'

export type { ChartRange }

export interface MetricEntry {
  samples: StatsSample[]
  /** The granularity the server served ("10s", "1m"). */
  interval: string
  loaded: boolean
  error: unknown
}

const EMPTY: MetricEntry = { samples: [], interval: '10s', loaded: false, error: null }

/** Seconds between two refreshes of a range: new points every 10 s for 15 minutes and 1 hour, every minute for 6 and 24 hours. */
export const REFRESH_MS: Record<ChartRange, number> = {
  '15m': 10_000,
  '1h': 10_000,
  '6h': 60_000,
  '24h': 60_000,
}

/**
 * Resource samples of units by range (GET /units/{id}/stats?range=). The
 * service page loads the range it shows and refreshes it while it is
 * visible; the data lives here, not in the component.
 */
export const useMetricsStore = defineStore('metrics', () => {
  const byKey = ref<Record<string, MetricEntry>>({})
  const key = (id: string, range: ChartRange) => `${id}|${range}`

  function entry(id: string, range: ChartRange): MetricEntry {
    return byKey.value[key(id, range)] ?? EMPTY
  }

  async function load(id: string, range: ChartRange): Promise<void> {
    const k = key(id, range)
    try {
      const r = await api.unitStats(id, range)
      byKey.value = {
        ...byKey.value,
        [k]: {
          samples: Array.isArray(r.samples) ? r.samples : [],
          interval: r.interval,
          loaded: true,
          error: null,
        },
      }
    } catch (error) {
      const prev = byKey.value[k] ?? EMPTY
      byKey.value = { ...byKey.value, [k]: { ...prev, loaded: true, error } }
    }
  }

  function forget(id: string): void {
    const next = { ...byKey.value }
    for (const k of Object.keys(next)) if (k.startsWith(`${id}|`)) delete next[k]
    byKey.value = next
  }

  return { byKey, entry, load, forget }
})
