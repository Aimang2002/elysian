<script setup lang="ts">
// One cell of the status card: a dot, a label and a two-digit monospace
// number. With `to` it is a link (the overview readouts open the list,
// filtered). On a phone the number comes first and the label is short.
import type { RouteLocationRaw } from 'vue-router'
import { RouterLink } from 'vue-router'

import { pad2 } from '@/utils/format'
import type { Tone } from '@/status/present'

import StatusDot from './StatusDot.vue'

defineProps<{
  label: string
  /** The label on a phone. */
  shortLabel?: string
  value: number
  tone: Tone
  /** Colour of the number: the default text colour, a status colour or the dimmed one. */
  numberTone?: 'default' | 'warn' | 'dim'
  to?: RouteLocationRaw
}>()
</script>

<template>
  <component :is="to ? RouterLink : 'div'" v-bind="to ? { to } : {}" class="readout" data-readout>
    <span class="label"
      ><StatusDot :tone="tone" /><span class="long">{{ label }}</span
      ><span class="short">{{ shortLabel ?? label }}</span></span
    >
    <span class="value" :class="`n-${numberTone ?? 'default'}`">{{ pad2(value) }}</span>
  </component>
</template>

<style scoped>
.readout {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 6px;
  min-width: 0;
  padding: 18px 20px;
  color: var(--text);
  text-decoration: none;
  border-left: 1px solid var(--line);
  transition: background var(--ease);
}
a.readout:hover {
  background: var(--hover);
  text-decoration: none;
}
.label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
}
.short {
  display: none;
}
.value {
  font-family: var(--font-mono);
  font-size: var(--fs-readout);
  font-weight: 600;
  line-height: 1;
}
.n-warn {
  color: var(--warn);
}
.n-dim {
  color: var(--text-3);
}
@media (max-width: 767px) {
  .readout {
    flex-direction: column-reverse;
    justify-content: flex-end;
    gap: 4px;
    padding: 12px 12px 14px;
    min-height: 44px;
  }
  .label {
    gap: 5px;
    font-size: 11px;
  }
  .long {
    display: none;
  }
  .short {
    display: inline;
  }
  .value {
    font-size: 22px;
  }
}
</style>
