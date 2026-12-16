// Arcs of a thin ring chart (SPEC-0022): pure geometry, so it is tested
// without a DOM. The ring is drawn in a 100x100 viewBox.

export const RING_R = 42
export const RING_C = 2 * Math.PI * RING_R
/** The gap between two segments, in viewBox units (about 2px at 7.5rem). */
export const RING_GAP = 1.6

export interface RingSegment {
  key: string
  label: string
  value: number
  /** A CSS colour, usually a token: `var(--ok)`. */
  color: string
  /** The value as shown in the tooltip; the raw value when absent. */
  text?: string
}

export interface RingArc {
  key: string
  /** stroke-dasharray: the drawn length, then the rest of the circle. */
  dash: string
  /** stroke-dashoffset: minus the start, so arcs run clockwise. */
  offset: number
  len: number
}

/**
 * The arcs for the segments with a positive value, in order, starting at
 * 12 o'clock (the caller rotates the circle by -90deg). Each arc gives up
 * RING_GAP at its end when there is more than one, never below zero.
 */
export function ringArcs(segments: ReadonlyArray<RingSegment>): RingArc[] {
  const shown = segments.filter((s) => Number.isFinite(s.value) && s.value > 0)
  const total = shown.reduce((a, s) => a + s.value, 0)
  if (total <= 0) return []
  const gap = shown.length > 1 ? RING_GAP : 0
  let start = 0
  return shown.map((s) => {
    const len = (s.value / total) * RING_C
    const drawn = Math.max(0, len - gap)
    const arc = { key: s.key, dash: `${drawn.toFixed(2)} ${RING_C.toFixed(2)}`, offset: -start, len }
    start += len
    return arc
  })
}

/** Categorical colours for ranked items, in fixed order; the rest is gray. */
export const SERIES_COLORS = ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)']
export const OTHER_COLOR = 'var(--muted)'

/**
 * Ranked items as ring segments: the first four keep their own colour,
 * anything after them joins "other" together with the given remainder.
 */
export function foldRanked(
  items: ReadonlyArray<{ key: string; label: string; value: number; text?: string }>,
  other: number,
  otherLabel: string,
  fmt: (v: number) => string,
): RingSegment[] {
  const head = items.slice(0, SERIES_COLORS.length)
  const rest = items.slice(SERIES_COLORS.length).reduce((a, it) => a + it.value, other)
  const out: RingSegment[] = head.map((it, i) => ({ ...it, color: SERIES_COLORS[i]! }))
  if (rest > 0)
    out.push({ key: 'other', label: otherLabel, value: rest, color: OTHER_COLOR, text: fmt(rest) })
  return out
}
