import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { StatsSample } from '@/api/types'
import type { ChartRange } from '@/ui/chart'

export type { ChartRange }

export interface MetricEntry {
  samples: StatsSample[]
  /** The granularity the server served ("10s", "1m", "10m", "1h"). */
  interval: string
  /** After a restart: up to this time (seconds) the points are stored minutes, a minute apart. */
  minutesUntil: number | null
  loaded: boolean
  error: unknown
}

const EMPTY: MetricEntry = { samples: [], interval: '10s', minutesUntil: null, loaded: false, error: null }

/**
 * Milliseconds between two refreshes of a range: new points every 10 s for
 * 15 minutes and 1 hour, every minute for 6 and 24 hours, and as a bucket
 * closes for 7 and 30 days (the server answers 304 in between).
 */
export const REFRESH_MS: Record<ChartRange, number> = {
  '15m': 10_000,
  '1h': 10_000,
  '6h': 60_000,
  '24h': 60_000,
  '7d': 600_000,
  '30d': 3_600_000,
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
          minutesUntil: r.minutes_until ? Math.floor(Date.parse(r.minutes_until) / 1000) : null,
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
