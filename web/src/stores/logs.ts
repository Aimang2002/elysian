import { defineStore } from 'pinia'
import { ref } from 'vue'

import { ApiError, buildUrl } from '@/api/http'
import { api, unitPath } from '@/api/client'
import type { LogLine } from '@/api/types'

const MAX_LINES = 5000

interface LogState {
  lines: LogLine[]
  status: 'idle' | 'connecting' | 'live' | 'error' | 'unavailable'
  /** Why the logs cannot be read (status unavailable): the API's details.cause and details.detail. */
  unavailable?: { cause: string; detail: string }
  paused: boolean
  /** Lines received while paused, appended on resume. */
  held: LogLine[]
}

/** Live log buffers of units while a detail page shows them. */
export const useLogsStore = defineStore('logs', () => {
  const byUnit = ref<Record<string, LogState>>({})
  const sources = new Map<string, EventSource>()

  /** The (reactive) buffer of a unit, created on first use. */
  function state(id: string): LogState {
    if (!byUnit.value[id]) byUnit.value[id] = { lines: [], status: 'idle', paused: false, held: [] }
    return byUnit.value[id]
  }

  function push(id: string, line: LogLine): void {
    const s = state(id)
    if (s.paused) {
      s.held.push(line)
      if (s.held.length > MAX_LINES) s.held.splice(0, s.held.length - MAX_LINES)
      return
    }
    s.lines.push(line)
    if (s.lines.length > MAX_LINES) s.lines.splice(0, s.lines.length - MAX_LINES)
  }

  function follow(id: string, tail = 500): void {
    if (sources.has(id)) return
    const s = state(id)
    s.lines = []
    s.status = 'connecting'
    const src = new EventSource(buildUrl(`${unitPath(id)}/logs`, { follow: 1, tail }))
    sources.set(id, src)
    src.onopen = () => (state(id).status = 'live')
    // The browser reconnects by itself; the server sends the tail again,
    // so the buffer starts over. An answer that is not a stream (the logs
    // cannot be read at all) ends the source: ask once to learn why.
    src.onerror = () => {
      state(id).status = 'error'
      state(id).lines = []
      if (src.readyState === 2) void explain(id, src)
    }
    src.addEventListener('gap', (ev: MessageEvent<string>) => {
      try {
        push(id, { ...(JSON.parse(ev.data) as LogLine), gap: true })
      } catch {
        // ignore malformed markers
      }
    })
    src.addEventListener('line', (ev: MessageEvent<string>) => {
      try {
        push(id, JSON.parse(ev.data) as LogLine)
      } catch {
        // ignore malformed lines
      }
    })
  }

  async function explain(id: string, src: EventSource): Promise<void> {
    try {
      await api.unitLogs(id, 1)
    } catch (e) {
      if (sources.get(id) !== src) return
      if (e instanceof ApiError && e.code === 'logs_unavailable') {
        const s = state(id)
        s.status = 'unavailable'
        s.unavailable = {
          cause: String(e.details?.cause ?? 'other'),
          detail: String(e.details?.detail ?? ''),
        }
      }
    }
  }

  function stop(id: string): void {
    sources.get(id)?.close()
    sources.delete(id)
    const s = byUnit.value[id]
    if (s) s.status = 'idle'
  }

  function setPaused(id: string, paused: boolean): void {
    const s = state(id)
    s.paused = paused
    if (!paused && s.held.length) {
      s.lines.push(...s.held)
      s.held = []
      if (s.lines.length > MAX_LINES) s.lines.splice(0, s.lines.length - MAX_LINES)
    }
  }

  return { byUnit, state, follow, stop, setPaused }
})
