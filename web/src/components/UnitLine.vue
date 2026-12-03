<script setup lang="ts">
// One unit as a line (design guide 6.2 and 6.3): a link with the state dot,
// the title over "name · meta", the near-hour CPU curve and the state word.
// The overview's source boards and the phone's service list use it. Quiet
// lines have no fill; lines that need attention have the soft fill of their
// colour, and so does their curve.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { UnitView } from '@/api/types'
import AlertMarker from '@/components/AlertMarker.vue'
import { usePhone } from '@/composables/useNarrow'
import { unitRoute } from '@/router'
import { rowMeta } from '@/status/describe'
import { present } from '@/status/present'
import Sparkline from '@/ui/Sparkline.vue'
import StatusDot from '@/ui/StatusDot.vue'

const props = defineProps<{
  unit: UnitView
  /** Near-hour CPU curve of the unit (null: no samples). */
  spark?: ReadonlyArray<number | null> | null
  now: number
}>()
const { t, te } = useI18n()
const phone = usePhone()

const pr = computed(() => present(props.unit))
const title = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)
const meta = computed(() => rowMeta(props.unit, props.now, t, te))
// Lines that are fine draw the curve in the accent colour; the others in
// their state's colour. Paused lines and lines without data fall back to the
// quiet line (the Sparkline decides).
const tone = computed(() => (pr.value.group === 'ok' ? ('accent' as const) : pr.value.tone))
const fill = computed(() => (pr.value.group === 'attention' ? pr.value.tone : null))
</script>

<template>
  <RouterLink
    :to="unitRoute(unit.id)"
    class="line"
    :class="{ 'fill-warn': fill === 'warn', 'fill-danger': fill === 'danger' }"
    :data-unit-row="unit.id"
    :data-state="pr.key"
  >
    <StatusDot :tone="pr.tone" />
    <span class="who">
      <span class="title">{{ title }} <AlertMarker :unit="unit.id" /></span>
      <span class="sub"
        ><span class="mono">{{ unit.unit.metadata.name }}</span
        ><template v-if="meta"> · {{ meta }}</template></span
      >
    </span>
    <Sparkline :values="spark ?? null" :tone="tone" :width="phone ? 56 : 96" :height="phone ? 20 : 24" />
    <span class="state" :class="`state-${pr.tone}`">{{ t(pr.label) }}</span>
  </RouterLink>
</template>

<style scoped>
.line {
  display: grid;
  grid-template-columns: 0.5rem minmax(0, 1fr) 6rem minmax(4rem, auto);
  align-items: center;
  gap: 0.875rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
  transition: background var(--ease);
}
.line:hover {
  background: var(--hover);
  text-decoration: none;
}
.fill-warn,
.fill-warn:hover {
  background: var(--warn-soft);
}
.fill-danger,
.fill-danger:hover {
  background: var(--danger-soft);
}
.who {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.title {
  overflow: hidden;
  font-weight: 500;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.sub {
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
  text-overflow: ellipsis;
}
.state {
  font-size: var(--fs-xs);
  text-align: right;
  white-space: nowrap;
  color: var(--text-2);
}
.state-warn {
  color: var(--warn);
}
.state-danger {
  color: var(--danger);
}
.state-busy {
  color: var(--busy);
}
.state-muted,
.state-unknown {
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .line {
    grid-template-columns: 0.5rem minmax(0, 1fr) 3.5rem auto;
    gap: 0.75rem;
    min-height: 3.5rem;
    padding: 0.5rem 1rem;
  }
}
</style>
