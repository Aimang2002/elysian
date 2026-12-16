<script setup lang="ts">
// Disk capacity as isometric columns (SPEC-0023): a faint glass column is
// the whole disk, the solid one inside it the used share, a dashed ring the
// warning threshold. When the card scrolls into view the percentages count
// up from 0 and the columns rise with them; after that, new values only move
// the columns. All of it is drawn from one tween, so number and height agree.
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'

import { formatBytes } from '@/utils/host'

export interface DiskColumn {
  mount: string
  device: string
  fstype: string
  used_bytes: number
  total_bytes: number
  percent: number
}

const props = defineProps<{
  disks: ReadonlyArray<DiskColumn>
  warning: number
  critical: number
}>()

// --- geometry (viewBox units) ------------------------------------------------------------
const W = 64 // front face width
const DX = 22 // depth, to the right
const DY = -13 // depth, upwards
const H = 170 // full column height
const VB = `-8 ${DY - 2} ${W + DX + 16} ${H - DY + 12}`
const pts = (a: Array<[number, number]>) => a.map(([x, y]) => `${x},${y}`).join(' ')

function faces(h: number) {
  const top = H - h
  return {
    front: { x: 0, y: top, width: W, height: Math.max(0, h) },
    side: pts([
      [W, H],
      [W + DX, H + DY],
      [W + DX, top + DY],
      [W, top],
    ]),
    top: pts([
      [0, top],
      [W, top],
      [W + DX, top + DY],
      [DX, top + DY],
    ]),
  }
}
const glass = faces(H)
const floor = pts([
  [-6, H + 6],
  [W + 6, H + 6],
  [W + DX + 10, H + DY + 2],
  [DX - 2, H + DY + 2],
])
const warnLine = computed(() => {
  const y = H - (Math.min(100, props.warning) / 100) * H
  return pts([
    [0, y],
    [W, y],
    [W + DX, y + DY],
  ])
})

// --- the tween --------------------------------------------------------------------------
const COUNT_MS = 900
const MOVE_MS = 600
const easeOut = (x: number) => 1 - Math.pow(1 - x, 3)
const clampPct = (p: number) => Math.min(100, Math.max(0, Number.isFinite(p) ? p : 0))

type Phase = 'waiting' | 'counting' | 'live'
const phase = ref<Phase>('waiting')
/** Shown column height per mount, in percent. */
const height = ref<Record<string, number>>({})
/** Counting progress, 0..1 (numbers are percent × this while counting). */
const progress = ref(0)

let from: Record<string, number> = {}
let to: Record<string, number> = {}
let start = 0
let dur = 0
let raf = 0

const reduced = () =>
  typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
const targets = () => Object.fromEntries(props.disks.map((d) => [d.mount, clampPct(d.percent)]))

function frame(now: number) {
  const e = easeOut(Math.min(1, (now - start) / dur))
  const next: Record<string, number> = {}
  for (const [k, v] of Object.entries(to)) next[k] = (from[k] ?? 0) + (v - (from[k] ?? 0)) * e
  height.value = next
  if (phase.value === 'counting') progress.value = e
  if (e < 1) {
    raf = requestAnimationFrame(frame)
    return
  }
  raf = 0
  phase.value = 'live'
  progress.value = 1
}
function tween(ms: number) {
  cancelAnimationFrame(raf)
  from = { ...height.value }
  to = targets()
  start = performance.now()
  dur = ms
  raf = requestAnimationFrame(frame)
}
function settle() {
  cancelAnimationFrame(raf)
  raf = 0
  height.value = targets()
  progress.value = 1
  phase.value = 'live'
}

function enter() {
  if (phase.value !== 'waiting') return
  if (reduced() || document.hidden) return settle()
  height.value = {}
  progress.value = 0
  phase.value = 'counting'
  tween(COUNT_MS)
}
function leave() {
  cancelAnimationFrame(raf)
  raf = 0
  height.value = {}
  progress.value = 0
  phase.value = 'waiting'
}

watch(
  () => props.disks.map((d) => `${d.mount}=${d.percent}`).join('|'),
  () => {
    if (phase.value === 'waiting') return
    if (phase.value === 'counting') {
      to = targets() // keep counting, towards the new values
      return
    }
    if (reduced() || document.hidden) return settle()
    tween(MOVE_MS)
  },
)

const root = ref<HTMLElement | null>(null)
let io: IntersectionObserver | null = null
const onVisibility = () => {
  if (!document.hidden && phase.value === 'counting') settle()
}
onMounted(() => {
  if (typeof IntersectionObserver === 'undefined' || !root.value) return settle()
  io = new IntersectionObserver(
    (entries) => {
      for (const e of entries) {
        if (e.isIntersecting && e.intersectionRatio >= 0.35) enter()
        else if (!e.isIntersecting) leave()
      }
    },
    { threshold: [0, 0.35] },
  )
  io.observe(root.value)
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  io?.disconnect()
  cancelAnimationFrame(raf)
  document.removeEventListener('visibilitychange', onVisibility)
})

// --- per column -------------------------------------------------------------------------
const uid = useId().replace(/[^\w-]/g, '')
const tone = (p: number) => (p >= props.critical ? 'danger' : p >= props.warning ? 'warn' : 'ok')
const cols = computed(() =>
  props.disks.map((d) => {
    const p = clampPct(d.percent)
    const shown = phase.value === 'counting' ? d.percent * progress.value : d.percent
    return {
      d,
      tone: tone(d.percent),
      label: `${(phase.value === 'waiting' ? 0 : shown).toFixed(1)}%`,
      tip: `${formatBytes(d.used_bytes)} / ${formatBytes(d.total_bytes)} · ${d.percent.toFixed(1)}%`,
      fill: faces(((height.value[d.mount] ?? (phase.value === 'live' ? p : 0)) / 100) * H),
    }
  }),
)
</script>

<template>
  <div ref="root" class="disks" data-disks :data-phase="phase">
    <div
      v-for="(c, i) in cols"
      :key="c.d.mount"
      class="col"
      :class="`t-${c.tone}`"
      :data-disk="c.d.mount"
      :data-tone="c.tone"
      :title="`${c.d.mount}\n${c.tip}`"
    >
      <b class="pct mono" data-disk-pct>{{ c.label }}</b>
      <svg
        :viewBox="VB"
        role="meter"
        :aria-valuenow="Math.round(c.d.percent)"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-label="c.d.mount"
      >
        <defs>
          <linearGradient :id="`${uid}-${i}`" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" class="stop-a" />
            <stop offset="1" class="stop-b" />
          </linearGradient>
        </defs>
        <polygon class="floor" :points="floor" />
        <polygon class="g-side" :points="glass.side" />
        <rect class="g-front" v-bind="glass.front" />
        <polygon class="g-top" :points="glass.top" />
        <polygon class="f-side" :points="c.fill.side" />
        <rect class="f-front" v-bind="c.fill.front" :fill="`url(#${uid}-${i})`" data-disk-fill />
        <polygon class="f-top" :points="c.fill.top" />
        <polyline class="warn-line" :points="warnLine" />
        <polygon class="edge" :points="glass.top" />
        <polyline class="edge" :points="`0,0 0,${H} ${W},${H} ${W + DX},${H + DY} ${W + DX},${DY}`" />
        <line class="edge" :x1="W" y1="0" :x2="W" :y2="H" />
      </svg>
      <span class="mount mono" :title="c.d.mount">{{ c.d.mount }}</span>
      <span class="size mono">{{ formatBytes(c.d.used_bytes) }} / {{ formatBytes(c.d.total_bytes) }}</span>
      <span class="dev mono">{{ c.d.device }} · {{ c.d.fstype }}</span>
    </div>
  </div>
</template>

<style scoped>
.disks {
  display: flex;
  justify-content: safe center;
  gap: 0.5rem;
  padding: 1.25rem 1.125rem 1rem;
  overflow-x: auto;
  scrollbar-width: thin;
}
.col {
  --tone: var(--accent);
  display: flex;
  flex: none;
  flex-direction: column;
  align-items: center;
  width: 13.75rem;
  min-width: 0;
}
.col.t-warn {
  --tone: var(--warn);
}
.col.t-danger {
  --tone: var(--danger);
}
.pct {
  margin-bottom: 0.25rem;
  font-size: var(--fs-lg);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.t-warn .pct,
.t-danger .pct {
  color: var(--tone);
}
svg {
  display: block;
  width: 6.375rem;
  overflow: visible;
  transition:
    filter 0.15s,
    transform 0.15s;
}
.col:hover svg {
  filter: brightness(1.12);
  transform: translateY(-0.1875rem);
}
.floor {
  fill: var(--line);
}
.g-side {
  fill: color-mix(in oklab, var(--tone) 6%, transparent);
}
.g-front {
  fill: color-mix(in oklab, var(--tone) 4%, transparent);
}
.g-top {
  fill: color-mix(in oklab, var(--tone) 10%, transparent);
}
.f-side {
  fill: color-mix(in oklab, var(--tone) 62%, black);
}
.stop-a {
  stop-color: var(--tone);
}
.stop-b {
  stop-color: color-mix(in oklab, var(--tone) 55%, transparent);
}
.f-top {
  fill: color-mix(in oklab, var(--tone) 55%, white);
}
.warn-line {
  fill: none;
  stroke: var(--warn);
  stroke-width: 1;
  stroke-dasharray: 3 3;
  opacity: 0.55;
}
.edge {
  fill: none;
  stroke: var(--line-2);
  stroke-width: 1;
}
.mount {
  max-width: 100%;
  margin-top: 0.625rem;
  overflow: hidden;
  font-size: var(--fs-sm);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.size {
  font-size: var(--fs-xs);
  color: var(--text-2);
}
.dev {
  font-size: var(--fs-mono-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .disks {
    justify-content: flex-start;
    padding-inline: 1rem;
  }
  .col {
    width: 10.5rem;
  }
  svg {
    width: 5.125rem;
  }
}
@media (prefers-reduced-motion: reduce) {
  svg {
    transition: none;
  }
}
</style>
