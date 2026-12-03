import { computed, ref, type ComputedRef } from 'vue'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'

import { DEFAULT_PAGE_SIZE, pageCount, parsePage, parseSize } from '@/utils/pager'

const storageKey = (list: string) => `ops.pageSize.${list}`

function storedSize(list: string): number | undefined {
  try {
    return parseSize(Number(localStorage.getItem(storageKey(list))))
  } catch {
    return undefined
  }
}

export interface Pager {
  /** The current page, from `?page=` (1 when absent). */
  page: ComputedRef<number>
  /** The page size, from `?size=`, else this list's remembered size, else 50. */
  size: ComputedRef<number>
  /** Items before the current page. */
  offset: ComputedRef<number>
  /** Opens a page (a new history entry, so Back returns to the previous page). */
  go: (page: number) => void
  /** Changes the page size: remembered for this list, back to page 1. */
  setSize: (size: number) => void
  /** Back to page 1 without a history entry (a filter changed). */
  reset: (query?: LocationQueryRaw) => void
  /** Goes to the last page when the current one is past the end. */
  clamp: (total: number) => void
}

/**
 * Paging state of one list (SPEC-0010 3.2), kept in the address bar as
 * `?page=&size=` so a reload, Back or a shared link opens the same page; the
 * size is also remembered per list in localStorage.
 */
export function usePager(list: string): Pager {
  const route = useRoute()
  const router = useRouter()
  const remembered = ref(storedSize(list) ?? DEFAULT_PAGE_SIZE)
  const page = computed(() => parsePage(route.query.page))
  const size = computed(() => parseSize(route.query.size) ?? remembered.value)
  const offset = computed(() => (page.value - 1) * size.value)

  const query = (q: LocationQueryRaw, p: number, s: number): LocationQueryRaw => {
    const out: LocationQueryRaw = { ...q, page: String(p), size: String(s) }
    if (p === 1) delete out.page
    return out
  }
  function go(p: number): void {
    if (p === page.value) return
    void router.push({ query: query(route.query, Math.max(1, p), size.value), hash: route.hash })
  }
  function setSize(s: number): void {
    remembered.value = s
    try {
      localStorage.setItem(storageKey(list), String(s))
    } catch {
      // Private mode: the size lasts for this page only.
    }
    void router.push({ query: query(route.query, 1, s), hash: route.hash })
  }
  function reset(q: LocationQueryRaw = route.query): void {
    const next = { ...q }
    delete next.page
    void router.replace({ query: next, hash: route.hash })
  }
  function clamp(total: number): void {
    const last = pageCount(total, size.value)
    if (page.value > last)
      void router.replace({ query: query(route.query, last, size.value), hash: route.hash })
  }
  return { page, size, offset, go, setSize, reset, clamp }
}
