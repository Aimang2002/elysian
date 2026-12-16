<script setup lang="ts">
// Temperatures as gauges (SPEC-0024): a 240° arc from 0 to 100 °C per
// sensor, an outer band from the warning level (warn) and from the critical
// level (danger), a notch at the last 24 hours' highest, the reading in the
// middle. They count up with the disk columns' tween (countUp.ts).
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { useCountUp } from './countUp'

export interface TempGauge {
  id: string
  name: string
  /** Second line: the raw sensor name, or device · model. */
  sub?: string
  celsius: number
  /** Highest of the last 24 hours, when known. */
  peak: number | null
  warning?: number
  critical?: number
}

const props = defineProps<{ gauges: ReadonlyArray<TempGauge> }>()
const { t } = useI18n()

// --- geometry (viewBox units) ------------------------------------------------------------
const CX = 80
const CY = 70
const R = 54 // the arc
const RO = 63 // the outer band
const A0 = 150 // degrees, 0 °C (lower left); 100 °C is A0 + SPAN (lower right)
const SPAN = 240
/** The unit under the reading: a symbol, the same in every language. */
const UNIT = '°C'
const clamp = (v: number) => Math.min(100, Math.max(0, Number.isFinite(v) ? v : 0))
const ang = (v: number) => ((A0 + (clamp(v) / 100) * SPAN) * Math.PI) / 180
const at = (v: number, r: number): [number, number] => [CX + r * Math.cos(ang(v)), CY + r * Math.sin(ang(v))]
const f = (n: number) => Math.round(n * 100) / 100
function arc(v0: number, v1: number, r: number): string {
  const [x0, y0] = at(v0, r)
  const [x1, y1] = at(v1, r)
  const large = ((clamp(v1) - clamp(v0)) / 100) * SPAN > 180 ? 1 : 0
  return `M${f(x0)} ${f(y0)} A${r} ${r} 0 ${large} 1 ${f(x1)} ${f(y1)}`
}
const track = arc(0, 100, R)
const [zeroX, zeroY] = at(0, R)
const [fullX, fullY] = at(100, R)

// --- the count-up -----------------------------------------------------------------------
const root = ref<HTMLElement | null>(null)
const { phase, shapeOf, counted } = useCountUp(root, () =>
  Object.fromEntries(props.gauges.map((g) => [g.id, clamp(g.celsius)])),
)

const toneOf = (g: TempGauge) =>
  g.critical !== undefined && g.celsius >= g.critical
    ? 'danger'
    : g.warning !== undefined && g.celsius >= g.warning
      ? 'warn'
      : 'ok'

const rows = computed(() =>
  props.gauges.map((g) => {
    const v = shapeOf(g.id, clamp(g.celsius))
    const peak = g.peak === null ? null : { a: at(g.peak, R - 7), b: at(g.peak, R + 7) }
    return {
      g,
      tone: toneOf(g),
      value: v > 0.2 ? arc(0, v, R) : null,
      warnBand:
        g.warning !== undefined && clamp(g.warning) < 100
          ? arc(g.warning, Math.min(g.critical ?? 100, 100), RO)
          : null,
      critBand: g.critical !== undefined && clamp(g.critical) < 100 ? arc(g.critical, 100, RO) : null,
      peak,
      label: Math.round(counted(g.celsius)),
    }
  }),
)
</script>

<template>
  <div ref="root" class="gauges" data-temps :data-phase="phase">
    <div
      v-for="x in rows"
      :key="x.g.id"
      class="gauge"
      :class="`t-${x.tone}`"
      :data-temp="x.g.id"
      :data-tone="x.tone"
    >
      <svg
        viewBox="0 0 160 118"
        role="meter"
        :aria-valuenow="Math.round(x.g.celsius)"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-label="x.g.name"
      >
        <path class="track" :d="track" />
        <path v-if="x.warnBand" class="band-warn" :d="x.warnBand" data-temp-band="warn" />
        <path v-if="x.critBand" class="band-crit" :d="x.critBand" data-temp-band="critical" />
        <path v-if="x.value" class="value" :d="x.value" data-temp-arc />
        <line
          v-if="x.peak"
          class="peak"
          :x1="x.peak.a[0]"
          :y1="x.peak.a[1]"
          :x2="x.peak.b[0]"
          :y2="x.peak.b[1]"
          data-temp-peak
        />
        <text class="num" font-size="24" :x="CX" :y="CY + 8" text-anchor="middle" data-temp-num>
          {{ x.label }}
        </text>
        <text class="unit" font-size="11" :x="CX" :y="CY + 26" text-anchor="middle">{{ UNIT }}</text>
        <text class="end" font-size="10" :x="zeroX + 6" :y="zeroY + 16" text-anchor="start">{{ 0 }}</text>
        <text class="end" font-size="10" :x="fullX - 6" :y="fullY + 16" text-anchor="end">{{ 100 }}</text>
      </svg>
      <span class="name">{{ x.g.name }}</span>
      <span v-if="x.g.sub" class="sub mono" :title="x.g.sub">{{ x.g.sub }}</span>
      <span v-if="x.g.peak !== null" class="max mono">{{
        t('resources.power.max24', { v: Math.round(x.g.peak) })
      }}</span>
    </div>
  </div>
</template>

<style scoped>
.gauges {
  display: flex;
  justify-content: safe space-around;
  gap: 0.5rem;
  padding: 1.25rem 1.125rem 1rem;
  overflow-x: auto;
  scrollbar-width: thin;
}
.gauge {
  --tone: var(--accent);
  display: flex;
  flex: none;
  flex-direction: column;
  align-items: center;
  width: 9rem;
  min-width: 0;
}
.gauge.t-warn {
  --tone: var(--warn);
}
.gauge.t-danger {
  --tone: var(--danger);
}
svg {
  display: block;
  width: 8rem;
  overflow: visible;
}
path {
  fill: none;
}
.track {
  stroke: var(--line-2);
  stroke-width: 9;
  stroke-linecap: round;
}
.value {
  stroke: var(--tone);
  stroke-width: 9;
  stroke-linecap: round;
}
.band-warn {
  stroke: var(--warn);
  stroke-width: 3;
  opacity: 0.55;
}
.band-crit {
  stroke: var(--danger);
  stroke-width: 3;
  opacity: 0.6;
}
.peak {
  stroke: var(--text-2);
  stroke-width: 2;
  stroke-linecap: round;
}
.num {
  font-family: var(--font-mono);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  fill: var(--text);
}
.t-warn .num,
.t-danger .num {
  fill: var(--tone);
}
.unit,
.end {
  font-family: var(--font-mono);
  fill: var(--text-3);
}
.name {
  margin-top: 0.125rem;
  font-size: var(--fs-sm);
  font-weight: 600;
}
.sub {
  max-width: 100%;
  overflow: hidden;
  font-size: var(--fs-mono-xs);
  color: var(--text-3);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.max {
  font-size: var(--fs-xs);
  color: var(--text-2);
}
@media (max-width: 47.9375em) {
  .gauges {
    justify-content: flex-start;
    padding-inline: 1rem;
  }
  .gauge {
    width: 8.5rem;
  }
  svg {
    width: 7.5rem;
  }
}
</style>
