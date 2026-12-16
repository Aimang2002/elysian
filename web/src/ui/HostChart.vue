<script setup lang="ts">
// The resources page's chart (SPEC-0008 3.5, design guide 7.3): one or more
// series of one quantity on one y axis, drawn by uPlot. Like MetricChart it
// reads colours and font from the tokens, recolours on a theme change,
// resizes with its box and replaces data in place; a null breaks the line.
// Series of one kind keep a fixed colour (series 1-4), a reference line
// (a total) is dashed in --line-strong; with more than one series a legend
// names them. Stacked charts draw running sums with the bands between them
// filled; the tooltip always shows each series' own value. Each legend
// entry is a toggle (SPEC-0017): pressed, the chart draws that series alone;
// pressed again, everything comes back.
import uPlot from 'uplot'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useTheme } from '@/theme/useTheme'
import { HOST_TICKS, axisValue, formatValue, stack, type HostRange, type HostUnit } from '@/utils/host'

import {
  CHART_HEIGHT,
  CHART_HEIGHT_PX,
  DAY_RANGES,
  AXIS_END_ROOM,
  canvasPx,
  clock,
  isolatedIndices,
  niceMax,
  snapWindow,
  timeSplits,
  type ChartSize,
} from './chart'

export interface ChartLine {
  key: string
  label: string
  values: ReadonlyArray<number | null>
  /** A fixed series colour, or `ref` for a dashed reference line (a total). */
  color: 1 | 2 | 3 | 4 | 'ref'
}

const props = withDefaults(
  defineProps<{
    /** Seconds since the epoch, shared by every line. */
    times: ReadonlyArray<number>
    lines: ReadonlyArray<ChartLine>
    unit: HostUnit
    /** The accessible name ("CPU 使用率，近 1 小时"). */
    label: string
    range?: HostRange
    stacked?: boolean
    /** Height: a --chart-h token (clamp of rem and window height). */
    size?: ChartSize
    /** What to say while there is no value at all ("采集中", "暂无数据"). */
    emptyText?: string
  }>(),
  { range: '1h', stacked: false, size: 'md', emptyText: '' },
)
const { t } = useI18n()
const { mode } = useTheme()

const host = ref<HTMLElement | null>(null)
const tip = ref<{
  show: boolean
  left: number
  top: number
  flip: boolean
  time: string
  rows: Array<{ key: string; label: string; color: string; value: string }>
}>({
  show: false,
  left: 0,
  top: 0,
  flip: false,
  time: '',
  rows: [],
})

/** The legend entry drawn alone, or null for every line. */
const focus = ref<string | null>(null)
const toggle = (key: string) => (focus.value = focus.value === key ? null : key)
// The focused line went away (another core, a disk unplugged): show everything again.
watch(
  () => props.lines.map((l) => l.key),
  (keys) => {
    if (focus.value !== null && !keys.includes(focus.value)) focus.value = null
  },
)
/** The lines drawn: all of them, or the focused one. */
const shown = computed(() =>
  focus.value === null ? props.lines : props.lines.filter((l) => l.key === focus.value),
)

const hasData = computed(() => shown.value.some((l) => l.values.some((v) => v !== null && v !== undefined)))
const legend = computed(() => props.lines.length > 1)
/** The lines that stack (reference lines never do). */
const stackedLines = computed(() => shown.value.filter((l) => l.color !== 'ref'))

const colors: Record<string, string> = {}
function readColors(): void {
  const css = getComputedStyle(document.documentElement)
  const v = (name: string) => css.getPropertyValue(name).trim()
  for (const n of [1, 2, 3, 4]) {
    colors[`s${n}`] = v(`--series-${n}`)
    colors[`f${n}`] = v(`--series-${n}-fill`)
  }
  colors.ref = v('--line-strong')
  colors.text = v('--text-3')
  colors.grid = v('--line')
  colors.surface = v('--pop')
}
const stroke = (l: ChartLine) => (l.color === 'ref' ? colors.ref! : colors[`s${l.color}`]!)
const fillOf = (l: ChartLine) => (l.color === 'ref' ? undefined : colors[`f${l.color}`])

/** The drawn values: running sums for a stacked chart. */
function drawn(): Array<Array<number | null>> {
  if (!props.stacked) return shown.value.map((l) => [...l.values])
  const sums = stack(stackedLines.value.map((l) => l.values))
  let k = 0
  return shown.value.map((l) => (l.color === 'ref' ? [...l.values] : sums[k++]!))
}

function data(): uPlot.AlignedData {
  return [[...props.times], ...drawn()] as uPlot.AlignedData
}

let plot: uPlot | null = null
let observer: ResizeObserver | null = null

function xRange(): [number, number] {
  const times = props.times
  const end = times.length ? times[times.length - 1]! : Math.floor(Date.now() / 1000)
  const { step, window } = HOST_TICKS[props.range]
  return snapWindow(end, window, step, new Date(end * 1000).getTimezoneOffset() * -60)
}

function dateLabel(sec: number): string {
  const d = new Date(sec * 1000)
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function yMax(max: number): number {
  const top = niceMax(max)
  // A percentage never needs an axis above 100.
  return props.unit === 'percent' && max <= 100 ? Math.min(top, 100) : top
}

/** The plot's height in px: its box (sized by the --chart-h tokens), before layout the default. */
function plotHeight(): number {
  const h = Math.floor(host.value?.clientHeight ?? 0)
  return h > 0 ? h : CHART_HEIGHT_PX[props.size]
}

function options(width: number): uPlot.Options {
  const font = `${canvasPx(0.6875)}px "JetBrains Mono", ui-monospace, monospace`
  const lines = shown.value
  const series: uPlot.Series[] = [{}]
  lines.forEach((l, i) => {
    const s: uPlot.Series = {
      label: l.label,
      stroke: () => stroke(l),
      width: l.color === 'ref' ? 1.5 : 2,
      spanGaps: false,
      points: {
        show: true,
        size: 5,
        width: 0,
        fill: () => stroke(l),
        stroke: () => stroke(l),
        filter: (u) => isolatedIndices(u.data[i + 1] as Array<number | null>),
      },
    }
    if (l.color === 'ref') s.dash = [6, 4]
    // Unstacked: each series fills to zero; stacked: only the bottom one,
    // the bands fill between the others.
    const first = stackedLines.value[0] === l
    if (l.color !== 'ref' && (!props.stacked || first)) s.fill = () => fillOf(l)!
    series.push(s)
  })
  const bands: uPlot.Band[] = []
  if (props.stacked) {
    const idx = lines.map((l, i) => (l.color === 'ref' ? -1 : i + 1)).filter((i) => i > 0)
    for (let k = 1; k < idx.length; k++) {
      const l = lines[idx[k]! - 1]!
      bands.push({ series: [idx[k]!, idx[k - 1]!], fill: () => fillOf(l)! })
    }
  }
  const step = HOST_TICKS[props.range].step
  return {
    width,
    height: plotHeight(),
    legend: { show: false },
    padding: [canvasPx(0.75), canvasPx(AXIS_END_ROOM), 0, 0],
    cursor: {
      x: true,
      y: false,
      drag: { x: false, y: false, setScale: false },
      points: { size: 7, width: 2, stroke: () => colors.surface!, fill: (u, i) => stroke(lines[i - 1]!) },
    },
    scales: {
      x: { time: true, range: () => xRange() },
      y: { range: (_u, _min, max) => [0, yMax(max)] },
    },
    bands,
    axes: [
      {
        font,
        stroke: () => colors.text!,
        grid: { show: false },
        ticks: { show: false },
        size: canvasPx(1.625),
        gap: canvasPx(0.25),
        splits: (_u, _i, min, max) =>
          timeSplits(min, max, step, new Date(min * 1000).getTimezoneOffset() * -60),
        values: (_u, splits) =>
          splits.map((s) =>
            DAY_RANGES.includes(props.range) ? dateLabel(s) : clock(s, props.range === 'live'),
          ),
      },
      {
        font,
        stroke: () => colors.text!,
        grid: { stroke: () => colors.grid!, width: 1 },
        ticks: { show: false },
        size: canvasPx(3.375),
        gap: canvasPx(0.375),
        splits: (_u, _i, _min, max) => [0, max / 4, max / 2, (max * 3) / 4, max],
        values: (_u, splits) => splits.map((s) => axisValue(s, props.unit)),
      },
    ],
    series,
    hooks: { setCursor: [onCursor] },
  }
}

function onCursor(u: uPlot): void {
  u.over.classList.toggle('on', (u.cursor.left ?? -1) >= 0)
  const idx = u.cursor.idx
  if (idx == null || (u.cursor.left ?? -1) < 0) {
    if (tip.value.show) tip.value = { ...tip.value, show: false }
    return
  }
  const rows = shown.value
    .map((l) => ({ l, v: l.values[idx] ?? null }))
    .filter((x) => x.v !== null)
    .map(({ l, v }) => ({ key: l.key, label: l.label, color: stroke(l), value: formatValue(v!, props.unit) }))
  if (!rows.length) {
    if (tip.value.show) tip.value = { ...tip.value, show: false }
    return
  }
  const left = (u.cursor.left ?? 0) + u.over.offsetLeft
  const tops = drawn()
    .map((d) => d[idx])
    .filter((v) => v !== null && v !== undefined) as number[]
  const top = u.valToPos(Math.max(...tops), 'y') + u.over.offsetTop
  tip.value = {
    show: true,
    left,
    top,
    flip: left > u.width * 0.6,
    time: DAY_RANGES.includes(props.range)
      ? `${dateLabel(props.times[idx]!)} ${clock(props.times[idx]!, false)}`
      : clock(props.times[idx]!, props.range === '1h' || props.range === 'live'),
    rows,
  }
}

function bindTouch(u: uPlot): () => void {
  const over = u.over
  const move = (e: PointerEvent) => {
    if (e.pointerType !== 'touch') return
    const r = over.getBoundingClientRect()
    u.setCursor({ left: e.clientX - r.left, top: e.clientY - r.top })
  }
  const leave = (e: PointerEvent) => {
    if (e.pointerType === 'touch') u.setCursor({ left: -10, top: -10 })
  }
  over.addEventListener('pointermove', move)
  over.addEventListener('pointerdown', move)
  over.addEventListener('pointerup', leave)
  over.addEventListener('pointercancel', leave)
  return () => {
    over.removeEventListener('pointermove', move)
    over.removeEventListener('pointerdown', move)
    over.removeEventListener('pointerup', leave)
    over.removeEventListener('pointercancel', leave)
  }
}
let removeTouch: (() => void) | null = null

function destroy(): void {
  removeTouch?.()
  removeTouch = null
  plot?.destroy()
  plot = null
}

function build(): void {
  const el = host.value
  if (!el || plot || !hasData.value) return
  readColors()
  const width = Math.max(120, Math.floor(el.clientWidth))
  plot = new uPlot(options(width), data(), el)
  removeTouch = bindTouch(plot)
  void document.fonts?.ready.then(() => plot?.redraw())
}

onMounted(() => {
  build()
  if (typeof ResizeObserver !== 'undefined' && host.value) {
    observer = new ResizeObserver((entries) => {
      const w = Math.floor(entries[0]?.contentRect.width ?? 0)
      if (w <= 0) return
      const h = Math.floor(entries[0]?.contentRect.height ?? 0)
      if (plot) plot.setSize({ width: w, height: h > 0 ? h : plotHeight() })
      else build()
    })
    observer.observe(host.value)
  }
})

// The set of lines changed (a card appeared, a disk was added): build again.
const shape = computed(
  () => shown.value.map((l) => `${l.key}:${l.color}`).join('|') + (props.stacked ? '/s' : ''),
)
watch(shape, () => {
  destroy()
  void nextTick(build)
})
// New data: replace it, keep the chart.
watch(
  () => [props.times, shown.value.map((l) => l.values)],
  () => {
    if (!plot) return void nextTick(build)
    plot.setData(data(), true)
  },
)
watch(
  () => props.range,
  () => {
    destroy()
    void nextTick(build)
  },
)
watch(
  mode,
  () => {
    readColors()
    plot?.redraw(false, false)
  },
  { flush: 'post' },
)

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  destroy()
})
</script>

<template>
  <div class="hchart" data-host-chart>
    <ul v-if="legend" class="legend" data-chart-legend>
      <li v-for="l in lines" :key="l.key">
        <button
          type="button"
          class="key"
          :class="{ dim: focus !== null && focus !== l.key }"
          :aria-pressed="focus === l.key"
          :data-legend="l.key"
          @click="toggle(l.key)"
        >
          <span class="swatch" :class="l.color === 'ref' ? 'ref' : `c${l.color}`" />{{ l.label }}
        </button>
      </li>
    </ul>
    <div role="img" :aria-label="label">
      <div v-show="hasData" ref="host" class="plot" :style="{ height: CHART_HEIGHT[size] }" />
      <p v-if="!hasData" class="nodata" :style="{ minHeight: CHART_HEIGHT[size] }" data-chart-empty>
        {{ emptyText || t('chart.noData') }}
      </p>
    </div>
    <div
      v-if="tip.show"
      class="tip"
      :class="{ flip: tip.flip }"
      :style="{ left: `${tip.left}px`, top: `${tip.top}px` }"
      data-chart-tip
    >
      <span class="tip-time">{{ tip.time }}</span>
      <span v-for="r in tip.rows" :key="r.key" class="tip-row"
        ><span class="dot" :style="{ background: r.color }" /><span class="tip-label">{{ r.label }}</span
        ><b class="tip-value">{{ r.value }}</b></span
      >
    </div>
  </div>
</template>

<style scoped>
.hchart {
  position: relative;
  min-width: 0;
}
.plot {
  min-width: 0;
}
.legend {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.875rem;
  margin: 0 0 0.375rem;
  padding: 0;
  list-style: none;
  font-size: var(--fs-xs);
  color: var(--text-2);
}
.key {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.125rem 0.375rem;
  margin: 0 -0.375rem;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  transition: opacity 0.2s ease;
}
.key:hover {
  background: var(--hover);
}
.key[aria-pressed='true'] {
  color: var(--text);
}
.key.dim {
  opacity: 0.45;
}
@media (prefers-reduced-motion: reduce) {
  .key {
    transition: none;
  }
}
.swatch {
  width: 0.75rem;
  height: 0.1875rem;
  border-radius: 2px;
}
.swatch.c1 {
  background: var(--series-1);
}
.swatch.c2 {
  background: var(--series-2);
}
.swatch.c3 {
  background: var(--series-3);
}
.swatch.c4 {
  background: var(--series-4);
}
.swatch.ref {
  height: 0;
  border-top: 2px dashed var(--line-strong);
}
.nodata {
  display: flex;
  align-items: center;
  justify-content: center;
  margin: 0;
  padding: 0 1rem;
  text-align: center;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.plot :deep(.uplot) {
  width: min-content;
  line-height: 1.5;
}
.plot :deep(.u-wrap) {
  position: relative;
  user-select: none;
}
.plot :deep(.u-over),
.plot :deep(.u-under) {
  position: absolute;
}
.plot :deep(.u-over) {
  touch-action: pan-y;
}
.plot :deep(.u-under) {
  overflow: hidden;
}
.plot :deep(canvas) {
  display: block;
  position: relative;
  width: 100%;
  height: 100%;
}
.plot :deep(.u-cursor-x),
.plot :deep(.u-cursor-y) {
  position: absolute;
  left: 0;
  top: 0;
  pointer-events: none;
  will-change: transform;
}
.plot :deep(.u-hz .u-cursor-x) {
  height: 100%;
  border-right: 1px dashed var(--line-strong);
}
.plot :deep(.u-cursor-x),
.plot :deep(.u-cursor-y),
.plot :deep(.u-cursor-pt) {
  visibility: hidden;
}
.plot :deep(.u-over.on .u-cursor-x),
.plot :deep(.u-over.on .u-cursor-pt) {
  visibility: visible;
}
.plot :deep(.u-cursor-pt) {
  position: absolute;
  pointer-events: none;
  border-radius: 50%;
  will-change: transform;
}
.plot :deep(.u-select) {
  display: none;
}
.tip {
  position: absolute;
  z-index: 2;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 0.375rem 0.625rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--pop);
  box-shadow: var(--shadow-pop);
  color: var(--text);
  font-size: var(--fs-xs);
  white-space: nowrap;
  pointer-events: none;
  transform: translate(0.75rem, -110%);
}
.tip.flip {
  transform: translate(calc(-100% - 0.75rem), -110%);
}
.tip-time {
  color: var(--text-3);
  font-family: var(--font-mono);
}
.tip-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
}
.dot {
  width: 0.5rem;
  height: 0.5rem;
  border-radius: 50%;
}
.tip-label {
  color: var(--text-2);
}
.tip-value {
  margin-left: auto;
  padding-left: 0.625rem;
  font-family: var(--font-mono);
  font-weight: 600;
}
</style>
