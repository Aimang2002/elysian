<script setup lang="ts">
// A thin ring of shares (SPEC-0022): one <svg>, one circle per segment, a
// gray track underneath. Hovering a segment thickens it; its <title> names
// it. The size is the caller's (width of the root); the centre text is
// optional. Values never appear on the ring itself.
import { computed, ref } from 'vue'

import { RING_R, ringArcs, type RingSegment } from './ring'

const props = defineProps<{
  segments: ReadonlyArray<RingSegment>
  /** Accessible name of the whole ring. */
  label: string
  /** Big text in the middle (e.g. the used amount). */
  center?: string
  /** Small text under it. */
  sub?: string
}>()

const arcs = computed(() => {
  const by = new Map(props.segments.map((s) => [s.key, s]))
  return ringArcs(props.segments).map((a) => ({ ...a, seg: by.get(a.key)! }))
})
const hover = ref<string | null>(null)
</script>

<template>
  <div class="ring" role="img" :aria-label="label" :data-ring-segments="arcs.length">
    <svg viewBox="0 0 100 100" aria-hidden="true">
      <circle class="track" cx="50" cy="50" :r="RING_R" />
      <g transform="rotate(-90 50 50)">
        <circle
          v-for="a in arcs"
          :key="a.key"
          class="arc"
          :class="{ on: hover === a.key }"
          cx="50"
          cy="50"
          :r="RING_R"
          :stroke="a.seg.color"
          :stroke-dasharray="a.dash"
          :stroke-dashoffset="a.offset"
          :data-arc="a.key"
          @mouseenter="hover = a.key"
          @mouseleave="hover = null"
        >
          <title>{{ a.seg.label }} {{ a.seg.text ?? a.seg.value }}</title>
        </circle>
      </g>
    </svg>
    <div v-if="center || sub" class="mid">
      <b v-if="center" class="mono">{{ center }}</b>
      <span v-if="sub">{{ sub }}</span>
    </div>
  </div>
</template>

<style scoped>
.ring {
  position: relative;
  flex: none;
  width: 7.5rem;
  aspect-ratio: 1;
}
svg {
  display: block;
  width: 100%;
  height: 100%;
  overflow: visible;
}
circle {
  fill: none;
}
.track {
  stroke: var(--line);
  stroke-width: 8;
}
.arc {
  stroke-width: 8;
  cursor: default;
  transition:
    stroke-dasharray 0.6s cubic-bezier(0.2, 0.7, 0.2, 1),
    stroke-dashoffset 0.6s cubic-bezier(0.2, 0.7, 0.2, 1),
    stroke-width 0.15s;
}
.arc.on {
  stroke-width: 11;
}
.mid {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 0.125rem;
  pointer-events: none;
  text-align: center;
}
.mid b {
  font-size: var(--fs-md);
  font-weight: 600;
  white-space: nowrap;
}
.mid span {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (prefers-reduced-motion: reduce) {
  .arc {
    transition: none;
  }
}
</style>
