// Paging (SPEC-0010 3.2): the arithmetic behind the Pager component.

/** The page sizes a list offers; 10 unless the user chose another. */
export const PAGE_SIZES = [10, 20, 50, 100] as const
export const DEFAULT_PAGE_SIZE = 10

/** Number of pages (at least 1, so an empty list is "page 1 of 1"). */
export function pageCount(total: number, size: number): number {
  return Math.max(1, Math.ceil(Math.max(0, total) / Math.max(1, size)))
}

/** A page number from the address bar: a whole number of at least 1, else 1. */
export function parsePage(v: unknown): number {
  const n = typeof v === 'string' ? Number(v) : NaN
  return Number.isInteger(n) && n >= 1 ? n : 1
}

/** A page size from the address bar or storage: one of PAGE_SIZES, else undefined. */
export function parseSize(v: unknown): number | undefined {
  const n = typeof v === 'string' ? Number(v) : typeof v === 'number' ? v : NaN
  return (PAGE_SIZES as readonly number[]).includes(n) ? n : undefined
}

/**
 * The page buttons: the first and last page, the current page and two on
 * each side; a skipped run is one ellipsis ('gap'), but a gap of a single
 * page shows that page instead.
 */
export function pageItems(page: number, pages: number): Array<number | 'gap'> {
  const keep = new Set<number>([1, pages])
  for (let p = page - 2; p <= page + 2; p++) if (p >= 1 && p <= pages) keep.add(p)
  const sorted = [...keep].sort((a, b) => a - b)
  const out: Array<number | 'gap'> = []
  let prev = 0
  for (const p of sorted) {
    if (p - prev === 2) out.push(prev + 1)
    else if (p - prev > 2) out.push('gap')
    out.push(p)
    prev = p
  }
  return out
}
