<script setup lang="ts">
// The resource chart of the service page (ADR-0012, design guide 7.2): one
// series of one quantity on one y axis, drawn by uPlot. Colours and font
// come from the design tokens; a theme change recolours the chart without
// building it again, a size change resizes it, new data replaces the data
// without building it again. A missing sample (null) breaks the line.
// The tooltip is our own HTML, coloured by tokens, not uPlot's legend.
import uPlot from 'uplot'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useTheme } from '@/theme/useTheme'

import {
  DAY_RANGES,
  CHART_HEIGHT,
  CHART_HEIGHT_PX,
  RANGE_TICKS,
  AXIS_END_ROOM,
  canvasPx,
  clock,
  dayLabel,
  fmt,
  isolatedIndices,
  niceMax,
  snapWindow,
  timeSplits,
  withUnit,
  type ChartRange,
  type ChartSize,
} from './chart'

const props = withDefaults(
  defineProps<{
    /** Time in seconds since the epoch and one value per time; null means no sample. */
    series: { times: number[]; values: Array<number | null> }
    /** The unit shown on the axis and in the tooltip. */
    unit: '%' | 'MB'
    /** What the chart shows ("NapCat CPU"): its accessible name. */
    label: string
    /** The range shown, which sets how many time labels the axis has. */
    range?: ChartRange
    /** Height: a --chart-h token (clamp of rem and window height). */
    size?: ChartSize
  }>(),
  { range: '1h', size: 'md' },
)
const { t } = useI18n()
const { mode } = useTheme()

const host = ref<HTMLElement | null>(null)
const tip = ref({ show: false, left: 0, top: 0, flip: false, time: '', value: '' })

const TICKS = RANGE_TICKS

const hasData = computed(() => props.series.values.some((v) => v !== null))

/** Colours read from the tokens; mutated in place on a theme change and read when drawing. */
const colors = { line: '', fill: '', text: '', grid: '', cross: '', surface: '' }
function readColors(): void {
  const css = getComputedStyle(document.documentElement)
  const v = (name: string) => css.getPropertyValue(name).trim()
  colors.line = v('--series-1')
  colors.fill = v('--series-1-fill')
  colors.text = v('--text-3')
  colors.grid = v('--line')
  colors.cross = v('--line-strong')
  colors.surface = v('--pop')
}

const withUnitText = (v: number) => withUnit(v, props.unit)

function data(): uPlot.AlignedData {
  return [props.series.times, props.series.values] as uPlot.AlignedData
}

let plot: uPlot | null = null
let observer: ResizeObserver | null = null
let removeTouch: (() => void) | null = null

function xRange(): [number, number] {
  const times = props.series.times
  const end = times.length ? times[times.length - 1]! : Math.floor(Date.now() / 1000)
  const { step, window } = TICKS[props.range]
  return snapWindow(end, window, step, new Date(end * 1000).getTimezoneOffset() * -60)
}

/** The plot's height in px: its box (sized by the --chart-h tokens), before layout the default. */
function plotHeight(): number {
  const h = Math.floor(host.value?.clientHeight ?? 0)
  return h > 0 ? h : CHART_HEIGHT_PX[props.size]
}

function options(width: number): uPlot.Options {
  // An integer size: uPlot multiplies the first "<n>px" it finds by the pixel ratio.
  const font = `${canvasPx(0.6875)}px "JetBrains Mono", ui-monospace, monospace`
  return {
    width,
    height: plotHeight(),
    legend: { show: false },
    padding: [canvasPx(0.75), canvasPx(AXIS_END_ROOM), 0, 0],
    cursor: {
      x: true,
      y: false,
      drag: { x: false, y: false, setScale: false },
      points: {
        size: 9,
        width: 2,
        stroke: () => colors.surface,
        fill: () => colors.line,
      },
    },
    scales: {
      x: { time: true, range: () => xRange() },
      y: { range: (_u, _min, max) => [0, niceMax(max)] },
    },
    axes: [
      {
        font,
        stroke: () => colors.text,
        grid: { show: false },
        ticks: { show: false },
        size: canvasPx(1.625),
        gap: canvasPx(0.25),
        splits: (_u, _i, min, max) =>
          timeSplits(min, max, TICKS[props.range].step, new Date(min * 1000).getTimezoneOffset() * -60),
        values: (_u, splits) =>
          splits.map((s) => (DAY_RANGES.includes(props.range) ? dayLabel(s) : clock(s, false))),
      },
      {
        font,
        stroke: () => colors.text,
        grid: { stroke: () => colors.grid, width: 1 },
        ticks: { show: false },
        size: canvasPx(2.875),
        gap: canvasPx(0.375),
        splits: (_u, _i, _min, max) => [0, max / 4, max / 2, (max * 3) / 4, max],
        values: (_u, splits) => splits.map((s) => fmt(s)),
      },
    ],
    series: [
      {},
      {
        label: props.label,
        stroke: () => colors.line,
        fill: () => colors.fill,
        width: 2,
        spanGaps: false,
        // A sample with no neighbour cannot make a line: it is a point.
        points: {
          show: true,
          size: 5,
          width: 0,
          fill: () => colors.line,
          stroke: () => colors.line,
          filter: (u) => isolatedIndices(u.data[1] as Array<number | null>),
        },
      },
    ],
    hooks: { setCursor: [onCursor] },
  }
}

function onCursor(u: uPlot): void {
  // The crosshair, the dot and the tooltip exist only while the pointer is over the plot.
  u.over.classList.toggle('on', (u.cursor.left ?? -1) >= 0)
  const idx = u.cursor.idx
  const v = idx == null ? null : (props.series.values[idx] ?? null)
  if (idx == null || v === null || (u.cursor.left ?? -1) < 0) {
    if (tip.value.show) tip.value = { ...tip.value, show: false }
    return
  }
  const left = (u.cursor.left ?? 0) + u.over.offsetLeft
  const top = u.valToPos(v, 'y') + u.over.offsetTop
  const at = props.series.times[idx]!
  const wide = props.range !== '15m' && props.range !== '1h'
  tip.value = {
    show: true,
    left,
    top,
    flip: left > u.width * 0.6,
    time: DAY_RANGES.includes(props.range) ? `${dayLabel(at)} ${clock(at, false)}` : clock(at, !wide),
    value: withUnitText(v),
  }
}

/** Dragging a finger along the chart moves the cursor like a mouse does. */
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

function build(): void {
  const el = host.value
  if (!el || plot || !hasData.value) return
  readColors()
  const width = Math.max(120, Math.floor(el.clientWidth))
  plot = new uPlot(options(width), data(), el)
  removeTouch = bindTouch(plot)
  // The monospace font may arrive after the first draw.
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

// New data: replace it, keep the chart. The first data builds it.
watch(
  () => props.series,
  () => {
    if (!plot) return void nextTick(build)
    plot.setData(data(), true)
  },
)
// A range change moves the window and the labels.
watch(
  () => props.range,
  () => plot?.setData(data(), true),
)
// A theme change recolours the chart in place.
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
  removeTouch?.()
  removeTouch = null
  plot?.destroy()
  plot = null
})
</script>

<template>
  <div class="metric" role="img" :aria-label="label" data-metric-chart>
    <div v-show="hasData" ref="host" class="plot" :style="{ height: CHART_HEIGHT[size] }" />
    <p v-if="!hasData" class="nodata" :style="{ minHeight: CHART_HEIGHT[size] }" data-chart-empty>
      {{ t('chart.noData') }}
    </p>
    <div
      v-if="tip.show"
      class="tip"
      :class="{ flip: tip.flip }"
      :style="{ left: `${tip.left}px`, top: `${tip.top}px` }"
      data-chart-tip
    >
      <span class="tip-time">{{ tip.time }}</span>
      <b class="tip-value">{{ tip.value }}</b>
    </div>
  </div>
</template>

<style scoped>
.metric {
  position: relative;
  min-width: 0;
}
.plot {
  min-width: 0;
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
/* The few rules uPlot needs (its own stylesheet is not used: it carries
   colours of its own). */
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
/* The crosshair: a dashed vertical line. */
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
  gap: 1px;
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
.tip-value {
  font-family: var(--font-mono);
  font-weight: 600;
}
</style>
