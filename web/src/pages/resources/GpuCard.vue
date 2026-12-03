<script setup lang="ts">
// One GPU on the resources page (SPEC-0008 3.2, 3.5), by its state: ok
// shows utilisation and memory curves, temperature, power and the memory
// by service; no_metrics a grey line; driver_error and stale a warning
// with the first line of the error.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { HostGPU, HostSeriesResult } from '@/api/types'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'
import HostChart from '@/ui/HostChart.vue'
import Notice from '@/ui/Notice.vue'
import { formatBytes, formatValue, valuesOf, type HostRange } from '@/utils/host'

const props = defineProps<{
  gpu: HostGPU
  series: HostSeriesResult | null
  range: HostRange
  emptyText: string
}>()
const { t, te } = useI18n()
const units = useUnitsStore()

const times = computed(() => props.series?.times ?? [])
const k = (m: string) => `${m}{${props.gpu.id}}`
const title = computed(() =>
  props.gpu.vendor === 'intel' && props.gpu.state === 'no_metrics'
    ? t('resources.gpu.intel')
    : props.gpu.name,
)

const readouts = computed(() => {
  const g = props.gpu
  const out: Array<{ key: string; label: string; value: string }> = []
  if (g.utilization_percent !== undefined)
    out.push({
      key: 'util',
      label: t('resources.gpu.util'),
      value: formatValue(g.utilization_percent, 'percent'),
    })
  if (g.memory_used_bytes !== undefined)
    out.push({
      key: 'mem',
      label: t('resources.gpu.memory'),
      value: g.memory_total_bytes
        ? `${formatBytes(g.memory_used_bytes)} / ${formatBytes(g.memory_total_bytes)}`
        : formatBytes(g.memory_used_bytes),
    })
  if (g.temperature_celsius !== undefined)
    out.push({
      key: 'temp',
      label: t('resources.gpu.temp'),
      value: formatValue(g.temperature_celsius, 'celsius'),
    })
  if (g.power_watts !== undefined)
    out.push({
      key: 'power',
      label: t('resources.gpu.power'),
      value: g.power_limit_watts
        ? `${formatValue(g.power_watts, 'watts')} / ${formatValue(g.power_limit_watts, 'watts')}`
        : formatValue(g.power_watts, 'watts'),
    })
  if (g.fan_percent !== undefined)
    out.push({ key: 'fan', label: t('resources.gpu.fan'), value: formatValue(g.fan_percent, 'percent') })
  return out
})

/** GPU memory by managed unit, largest first, then the other processes. */
const byService = computed(() => {
  const sums = new Map<string, number>()
  let other = 0
  for (const p of props.gpu.processes ?? []) {
    if (p.unit) sums.set(p.unit, (sums.get(p.unit) ?? 0) + p.memory_bytes)
    else other += p.memory_bytes
  }
  const rows = [...sums.entries()]
    .sort((a, b) => b[1] - a[1])
    .map(([id, bytes]) => {
      const u = units.units[id]
      return {
        id,
        title: u?.unit.metadata.title || u?.unit.metadata.name || id.split('/').pop() || id,
        bytes,
      }
    })
  return { rows, other }
})

const stateText = computed(() =>
  te(`resources.gpu.state.${props.gpu.state}`)
    ? t(`resources.gpu.state.${props.gpu.state}`)
    : props.gpu.state,
)
</script>

<template>
  <article class="gpu" :data-gpu="gpu.id" :data-gpu-state="gpu.state">
    <header class="head">
      <h3 class="name">{{ title }}</h3>
      <span class="id mono">{{ gpu.id }}</span>
      <span class="state" :class="`st-${gpu.state}`">{{ stateText }}</span>
    </header>

    <p v-if="gpu.state === 'no_metrics'" class="grey" data-gpu-no-metrics>
      {{ t('resources.gpu.noMetrics', { name: title }) }}
    </p>
    <Notice
      v-else-if="gpu.state === 'driver_error' || gpu.state === 'stale'"
      tone="warn"
      class="warn"
      data-gpu-problem
    >
      <b>{{ t(`resources.gpu.${gpu.state === 'stale' ? 'staleTitle' : 'driverTitle'}`) }}</b>
      <span v-if="gpu.message" class="mono msg">{{ gpu.message }}</span>
    </Notice>
    <template v-else>
      <dl class="readouts">
        <div v-for="r in readouts" :key="r.key" class="ro" :data-gpu-readout="r.key">
          <dt>{{ r.label }}</dt>
          <dd class="mono">{{ r.value }}</dd>
        </div>
      </dl>
      <div class="charts">
        <HostChart
          :times="times"
          :lines="[
            {
              key: 'util',
              label: t('resources.gpu.util'),
              values: valuesOf(series, k('gpu.util')),
              color: 1,
            },
          ]"
          unit="percent"
          :range="range"
          size="xs"
          :empty-text="emptyText"
          :label="t('resources.gpu.utilAria', { name: title })"
        />
        <HostChart
          :times="times"
          :lines="[
            {
              key: 'used',
              label: t('resources.gpu.memUsed'),
              values: valuesOf(series, k('gpu.mem_used')),
              color: 1,
            },
            {
              key: 'total',
              label: t('resources.gpu.memTotal'),
              values: valuesOf(series, k('gpu.mem_total')),
              color: 'ref',
            },
          ]"
          unit="bytes"
          :range="range"
          size="xs"
          :empty-text="emptyText"
          :label="t('resources.gpu.memAria', { name: title })"
        />
      </div>
      <div v-if="byService.rows.length || byService.other > 0" class="services" data-gpu-services>
        <h4 class="sub">{{ t('resources.gpu.byService') }}</h4>
        <ul>
          <li v-for="r in byService.rows" :key="r.id">
            <RouterLink :to="unitRoute(r.id)" class="name" :title="r.title">{{ r.title }}</RouterLink>
            <span class="mono val">{{ formatBytes(r.bytes) }}</span>
          </li>
          <li v-if="byService.other > 0" class="other">
            <span>{{ t('resources.top.other') }}</span>
            <span class="mono">{{ formatBytes(byService.other) }}</span>
          </li>
        </ul>
      </div>
    </template>
  </article>
</template>

<style scoped>
.gpu {
  min-width: 0;
  padding: 1rem 1.125rem;
  border-top: 1px solid var(--line);
}
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.625rem;
  margin-bottom: 0.625rem;
}
.name {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 600;
}
.id {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.state {
  margin-left: auto;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.st-ok {
  color: var(--ok);
}
.st-driver_error,
.st-stale {
  color: var(--warn);
}
.grey {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.warn {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}
.msg {
  font-size: var(--fs-xs);
  overflow-wrap: anywhere;
}
.readouts {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 1.5rem;
  margin: 0 0 0.625rem;
}
.ro dt {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.ro dd {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 600;
}
.charts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(20rem, 100%), 1fr));
  gap: 0.75rem 1.125rem;
}
.sub {
  margin: 0.75rem 0 0.375rem;
  font-size: var(--fs-sm);
  font-weight: 600;
}
.services ul {
  margin: 0;
  padding: 0;
  list-style: none;
}
.services li {
  display: flex;
  justify-content: space-between;
  gap: 0.75rem;
  padding: 0.25rem 0;
  border-bottom: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.services .name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.services .val {
  flex: none;
  white-space: nowrap;
}
.other {
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .gpu {
    padding: 0.875rem 1rem;
  }
}
</style>
