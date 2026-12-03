<script setup lang="ts">
// The mini CPU curve of a row (ADR-0012): one <svg>, one <polyline> per
// unbroken run of values (a lone value is a small circle). No axes, grid or
// tooltip. The size is the caller's (96x24, 56x20 on a phone), so nothing is
// stretched.

import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { Tone } from '@/status/present'
import { remOf } from '@/utils/rem'

const props = withDefaults(
  defineProps<{
    /** CPU percent per bucket, oldest first; null for a bucket without samples. */
    values?: ReadonlyArray<number | null> | null
    /** `accent` for rows that are fine; a status tone for rows in that state. */
    tone?: 'accent' | Tone
    /** Size in the old pixel units (16 = 1rem; drawn in rem): 96x24, on a phone 56x20. */
    width?: number
    height?: number
  }>(),
  { values: null, tone: 'accent', width: 96, height: 24 },
)
const { t } = useI18n()

const PAD = 2
const W = computed(() => props.width)
const H = computed(() => props.height)

const present = computed(() => (props.values ?? []).filter((v): v is number => v !== null))
const max = computed(() => present.value.reduce((a, b) => Math.max(a, b), 0))

type Run = { points: string } | { cx: string; cy: string }

/**
 * Runs of consecutive non-null values: a polyline for two or more points,
 * a small circle for a lone one (a one-point polyline has no length and
 * would not be drawn properly).
 */
const runs = computed<Run[]>(() => {
  const vals = props.values ?? []
  if (present.value.length === 0 || vals.length < 2) return []
  // A fixed floor keeps a near-idle process flat instead of magnifying noise.
  const ceil = Math.max(10, max.value)
  const step = W.value / (vals.length - 1)
  const out: Run[] = []
  let cur: Array<[string, string]> = []
  const flush = () => {
    if (cur.length === 1) out.push({ cx: cur[0]![0], cy: cur[0]![1] })
    else if (cur.length) out.push({ points: cur.map(([x, y]) => `${x},${y}`).join(' ') })
    cur = []
  }
  vals.forEach((v, i) => {
    if (v === null) return flush()
    const y = H.value - PAD - (Math.min(v, ceil) / ceil) * (H.value - 2 * PAD)
    cur.push([(i * step).toFixed(1), y.toFixed(1)])
  })
  flush()
  return out
})

/** No data, or all buckets empty: a flat line on the floor in the quiet colour. */
const flat = computed(() => runs.value.length === 0)
const colour = computed(() => (flat.value ? 'muted' : props.tone))
const label = computed(() =>
  flat.value ? t('spark.none') : t('spark.label', { max: Math.round(max.value) }),
)
</script>

<template>
  <svg
    class="spark"
    :class="`spark-${colour}`"
    :width="width"
    :height="height"
    :style="{ width: remOf(width), height: remOf(height) }"
    :viewBox="`0 0 ${width} ${height}`"
    role="img"
    :aria-label="label"
    data-sparkline
  >
    <polyline v-if="flat" :points="`0,${height - 1} ${width},${height - 1}`" />
    <template v-for="(r, i) in runs" :key="i">
      <polyline v-if="'points' in r" :points="r.points" />
      <circle v-else :cx="r.cx" :cy="r.cy" r="1.6" class="dot" />
    </template>
  </svg>
</template>

<style scoped>
.spark {
  display: block;
  flex: none;
  overflow: visible;
}
.spark polyline {
  fill: none;
  stroke: var(--accent);
  stroke-width: 1.4;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.spark circle {
  fill: var(--accent);
  stroke: none;
}
.spark-ok polyline {
  stroke: var(--ok);
}
.spark-ok circle {
  fill: var(--ok);
}
.spark-warn polyline {
  stroke: var(--warn);
}
.spark-warn circle {
  fill: var(--warn);
}
.spark-danger polyline {
  stroke: var(--danger);
}
.spark-danger circle {
  fill: var(--danger);
}
.spark-busy polyline {
  stroke: var(--busy);
}
.spark-busy circle {
  fill: var(--busy);
}
.spark-muted polyline,
.spark-unknown polyline {
  stroke: var(--line-2);
}
.spark-muted circle,
.spark-unknown circle {
  fill: var(--line-2);
}
</style>
