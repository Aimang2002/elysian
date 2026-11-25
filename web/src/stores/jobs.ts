import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { Job } from '@/api/types'

import { useUnitsStore } from './units'

export const useJobsStore = defineStore('jobs', () => {
  const items = ref<Job[]>([])
  const nextCursor = ref<string | undefined>()
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref<unknown>(null)
  let unsubscribe: (() => void) | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  async function load(): Promise<void> {
    loading.value = true
    try {
      const page = await api.listJobs()
      items.value = page.items
      nextCursor.value = page.next_cursor
      loaded.value = true
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  async function loadMore(): Promise<void> {
    if (!nextCursor.value) return
    const page = await api.listJobs(nextCursor.value)
    items.value = [...items.value, ...page.items]
    nextCursor.value = page.next_cursor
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
      timer = setTimeout(() => void load(), 200)
    })
  }

  function unwatch(): void {
    unsubscribe?.()
    unsubscribe = null
  }

  return { items, nextCursor, loading, loaded, error, byId, load, loadMore, fetchJob, watchLive, unwatch }
})
