import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'

/** How often the curves are refreshed while a page that shows them is visible. */
export const SPARKLINE_POLL_MS = 30_000

/**
 * The near-hour CPU curves of every unit, from one request
 * (`GET /stats/sparklines`). Pages that draw rows call `watch()` while they
 * are mounted: the store polls every 30 seconds, but only while the page is
 * visible (`document.hidden` pauses it, becoming visible fetches at once).
 * It does not use the event stream.
 */
export const useSparklinesStore = defineStore('sparklines', () => {
  const byUnit = ref<Record<string, Array<number | null>>>({})
  const loaded = ref(false)
  let timer: ReturnType<typeof setInterval> | null = null
  let users = 0
  let busy = false

  async function load(): Promise<void> {
    if (busy) return
    busy = true
    try {
      const r = await api.sparklines()
      byUnit.value = r.units
      loaded.value = true
    } catch {
      // Curves are decoration: keep the last ones and try again at the next tick.
    } finally {
      busy = false
    }
  }

  const visible = (): boolean => typeof document === 'undefined' || !document.hidden

  function startTimer(): void {
    if (timer) return
    timer = setInterval(() => {
      if (visible()) void load()
    }, SPARKLINE_POLL_MS)
  }
  function stopTimer(): void {
    if (timer) clearInterval(timer)
    timer = null
  }
  function onVisibility(): void {
    if (visible()) {
      void load()
      startTimer()
    } else {
      stopTimer()
    }
  }

  /** Starts polling for one page; returns what that page calls when it goes away. */
  function watch(): () => void {
    users++
    if (users === 1) {
      document.addEventListener('visibilitychange', onVisibility)
      if (visible()) {
        void load()
        startTimer()
      }
    }
    let done = false
    return () => {
      if (done) return
      done = true
      users--
      if (users === 0) {
        document.removeEventListener('visibilitychange', onVisibility)
        stopTimer()
      }
    }
  }

  function reset(): void {
    byUnit.value = {}
    loaded.value = false
  }

  return { byUnit, loaded, load, watch, reset }
})
