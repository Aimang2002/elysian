import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { Job } from '@/api/types'

import { useUnitsStore } from './units'

/**
 * The jobs list, one page at a time (SPEC-0010): `offset` and `limit` are
 * the page shown. Live job events reload page 1; on another page they only
 * count the new jobs (`newCount`), so the page does not move under the user.
 */
export const useJobsStore = defineStore('jobs', () => {
  const items = ref<Job[]>([])
  const total = ref(0)
  const newCount = ref(0)
  const offset = ref(0)
  const limit = ref(50)
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref<unknown>(null)
  let unsubscribe: (() => void) | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  async function load(o = offset.value, l = limit.value): Promise<void> {
    offset.value = o
    limit.value = l
    loading.value = true
    try {
      const page = await api.listJobs({ offset: o, limit: l })
      items.value = page.items
      total.value = page.total
      newCount.value = 0
      loaded.value = true
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  /** On a later page: how many jobs arrived since it was loaded. */
  async function countNew(): Promise<void> {
    try {
      const page = await api.listJobs({ offset: 0, limit: 1 })
      newCount.value = Math.max(0, page.total - total.value)
    } catch {
      // The next event tries again.
    }
  }

  const byId = ref<Record<string, Job>>({})

  /** Loads one job (job detail page) and keeps it current. */
  async function fetchJob(id: string): Promise<void> {
    const j = await api.getJob(id)
    byId.value = { ...byId.value, [id]: j }
  }

  /**
   * Keeps loaded jobs current from the event stream while logged in, on
   * every page: the list's first page and any job opened in detail.
   */
  function watchLive(): void {
    if (unsubscribe) return
    unsubscribe = useUnitsStore().onEvent((ev) => {
      if (ev.type !== 'job.started' && ev.type !== 'job.finished' && ev.type !== 'job.updated') return
      if (ev.job_id && byId.value[ev.job_id]) void fetchJob(ev.job_id).catch(() => {})
      if (!loaded.value) return
      if (timer) clearTimeout(timer)
      timer = setTimeout(() => void (offset.value === 0 ? load() : countNew()), 200)
    })
  }

  function unwatch(): void {
    unsubscribe?.()
    unsubscribe = null
  }

  return {
    items,
    total,
    newCount,
    offset,
    limit,
    loading,
    loaded,
    error,
    byId,
    load,
    fetchJob,
    watchLive,
    unwatch,
  }
})
