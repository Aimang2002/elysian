import { remPx } from '@/utils/rem'

// Pure helpers of MetricChart: scale, tick positions and number formats.

/** The time ranges of the resource charts. */
export type ChartRange = '15m' | '1h' | '6h' | '24h' | '7d' | '30d'

export const CHART_RANGES: readonly ChartRange[] = ['15m', '1h', '6h', '24h', '7d', '30d']

/** Ranges whose labels are dates, not clock times. */
export const DAY_RANGES: readonly string[] = ['7d', '30d']

/** Seconds between two time labels, and the window shown, by range (design guide 7.2: 5 min, 15 min, 1 h, 6 h). */
export const RANGE_TICKS: Record<ChartRange, { step: number; window: number }> = {
  '15m': { step: 300, window: 900 },
  '1h': { step: 900, window: 3600 },
  '6h': { step: 3600, window: 21600 },
  '24h': { step: 21600, window: 86400 },
  '7d': { step: 86400, window: 604800 },
  '30d': { step: 432000, window: 2592000 },
}

/**
 * Indices of the values that stand alone (no neighbour on either side): a line
 * cannot show them, so they are drawn as points.
 */
export function isolatedIndices(values: ReadonlyArray<number | null | undefined>): number[] {
  const has = (i: number) => values[i] !== null && values[i] !== undefined
  const out: number[] = []
  for (let i = 0; i < values.length; i++) if (has(i) && !(i > 0 && has(i - 1)) && !has(i + 1)) out.push(i)
  return out
}

/** The top of the y axis: the data maximum rounded up to a tidy number (1, 2, 2.5, 5 times a power of ten). */
export function niceMax(max: number): number {
  if (!(max > 0)) return 1
  const v = max * 1.02
  const p = 10 ** Math.floor(Math.log10(v))
  const n = v / p
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10) * p
}

/**
 * The time window of a chart whose last point is `last`: `window` seconds
 * ending at the next label (a multiple of `step` in local time, as in
 * timeSplits). The labels then stay put while the curve grows to the right,
 * and the whole axis moves on by one step when the curve reaches the end;
 * a window that ended at the last point would slide with every sample.
 * `offset` is local time minus UTC, in seconds.
 */
export function snapWindow(last: number, window: number, step: number, offset: number): [number, number] {
  const end = Math.ceil((last + offset) / step) * step - offset
  return [end - window, end]
}

/** Room at the plot's right for the half of the last time label past the end, in rem. */
export const AXIS_END_ROOM = 1.75

/**
 * Time labels at multiples of `step` seconds in local time between min and
 * max (seconds since the epoch). `offset` is local time minus UTC, in seconds.
 */
export function timeSplits(min: number, max: number, step: number, offset: number): number[] {
  const out: number[] = []
  for (let k = Math.ceil((min + offset) / step); k * step - offset <= max; k++) out.push(k * step - offset)
  return out
}

const pad = (n: number) => String(n).padStart(2, '0')

/** Local HH:MM, or HH:MM:SS. */
/** "12-14": the month and day of a time (labels of the 7- and 30-day ranges). */
export function dayLabel(sec: number): string {
  const d = new Date(sec * 1000)
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export function clock(sec: number, withSeconds = false): string {
  const d = new Date(sec * 1000)
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  return withSeconds ? `${hm}:${pad(d.getSeconds())}` : hm
}

/** 12.5, 3, 412: one decimal below 100 when there is a fraction. */
export function fmt(v: number): string {
  const r = Math.round(v * 10) / 10
  return r >= 100 || Number.isInteger(r) ? String(Math.round(v)) : r.toFixed(1)
}

/** A value with its unit: `2.4%`, `412 MB`. */
export function withUnit(v: number, unit: '%' | 'MB'): string {
  return unit === '%' ? `${fmt(v)}%` : `${fmt(v)} MB`
}

/** Chart heights: the tokens in tokens.css (clamp of rem and vh). */
export type ChartSize = 'md' | 'sm' | 'xs'
export const CHART_HEIGHT: Record<ChartSize, string> = {
  md: 'var(--chart-h)',
  sm: 'var(--chart-h-sm)',
  xs: 'var(--chart-h-xs)',
}
/** The same heights at the default 16px root on a window up to 1000px tall: used before layout. */
export const CHART_HEIGHT_PX: Record<ChartSize, number> = { md: 200, sm: 150, xs: 140 }

/**
 * Canvas sizes in whole pixels for a rem length: uPlot draws on a canvas and
 * takes numbers, so its font and axis room follow the root font size here.
 */
export function canvasPx(rem: number): number {
  return Math.round(remPx(rem))
}
