import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

import { api } from '@/api/client'
import type { Approval, ApprovalDetail } from '@/api/types'

import { useUnitsStore } from './units'

/**
 * Approval tickets (SPEC-0007 3.2): the pending count is the navigation
 * badge, the list and the open ticket are kept current from approval.*
 * events (and a reconnected stream). A principal without jobs:read simply
 * sees none.
 */
export const useApprovalsStore = defineStore('approvals', () => {
  const pending = ref(0)
  const items = ref<Approval[]>([])
  /** Tickets with the current filter; the page shown is offset/limit (SPEC-0010). */
  const total = ref(0)
  const newCount = ref(0)
  const offset = ref(0)
  const limit = ref(50)
  /** The state filter of the list ('' is every state). */
  const filter = ref<string>('pending')
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  const byId = ref<Record<string, ApprovalDetail>>({})
  let unsubscribe: (() => void) | null = null
  let stopWatch: (() => void) | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  /** Only the badge (on every page). */
  async function loadCount(): Promise<void> {
    try {
      const page = await api.listApprovals({ state: 'pending', limit: 1 })
      pending.value = page.counts.pending
    } catch {
      pending.value = 0
    }
  }

  /** The list with the current filter. */
  async function load(o = offset.value, l = limit.value): Promise<void> {
    offset.value = o
    limit.value = l
    loading.value = true
    try {
      const page = await api.listApprovals({ state: filter.value || undefined, offset: o, limit: l })
      items.value = page.items
      total.value = page.total
      newCount.value = 0
      pending.value = page.counts.pending
      error.value = null
      loaded.value = true
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  /** On a later page: how many tickets arrived since it was loaded. */
  async function countNew(): Promise<void> {
    try {
      const page = await api.listApprovals({ state: filter.value || undefined, offset: 0, limit: 1 })
      newCount.value = Math.max(0, page.total - total.value)
      pending.value = page.counts.pending
    } catch {
      // The next event tries again.
    }
  }

  async function setFilter(state: string): Promise<void> {
    filter.value = state
    loaded.value = false
    await load(0)
  }

  async function fetchOne(id: string): Promise<void> {
    const d = await api.getApproval(id)
    byId.value = { ...byId.value, [id]: d }
  }

  async function approve(id: string, comment?: string): Promise<void> {
    try {
      const d = await api.approve(id, comment)
      byId.value = { ...byId.value, [id]: d }
    } finally {
      // A refused approval may still have changed the ticket (plan_stale).
      await fetchOne(id).catch(() => {})
      void loadCount()
    }
  }

  async function reject(id: string, comment: string): Promise<void> {
    const d = await api.reject(id, comment)
    byId.value = { ...byId.value, [id]: d }
    void loadCount()
  }

  function refresh(id?: string): void {
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => {
      void loadCount()
      if (loaded.value) void (offset.value === 0 ? load() : countNew())
    }, 200)
    if (id && byId.value[id]) void fetchOne(id).catch(() => {})
  }

  function watchLive(): void {
    if (unsubscribe) return
    const units = useUnitsStore()
    unsubscribe = units.onEvent((ev) => {
      if (ev.type === 'approval.created' || ev.type === 'approval.updated') {
        refresh(typeof ev.data?.id === 'string' ? ev.data.id : undefined)
      } else if (ev.type === 'job.finished' || ev.type === 'job.started') {
        // The job of an open ticket moved on.
        for (const [id, d] of Object.entries(byId.value)) {
          if (d.approval.job_id === ev.job_id) void fetchOne(id).catch(() => {})
        }
      }
    })
    stopWatch = watch(
      () => units.connection,
      (st, prev) => {
        if (st === 'live' && prev === 'reconnecting') refresh()
      },
    )
  }

  function unwatch(): void {
    unsubscribe?.()
    stopWatch?.()
    unsubscribe = stopWatch = null
    pending.value = 0
    items.value = []
    byId.value = {}
    loaded.value = false
  }

  return {
    pending,
    items,
    total,
    newCount,
    offset,
    limit,
    filter,
    loaded,
    loading,
    error,
    byId,
    loadCount,
    load,
    setFilter,
    fetchOne,
    approve,
    reject,
    watchLive,
    unwatch,
  }
})
