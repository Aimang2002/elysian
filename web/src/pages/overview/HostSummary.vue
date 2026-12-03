<script setup lang="ts">
// The overview's row of resource cards (SPEC-0008 3.5): CPU, memory, GPU
// (only when one is detected), disk and, with a battery, power; each with
// its current value and the last hour's mini curve, each a link to its
// section of 10 资源. Nothing is shown without host:read, on systems other
// than Linux, or while the snapshot cannot be read. The values follow the
// refresh rate chosen on 10 资源 (SPEC-0009); the curves stay the hour.
import { computed, onBeforeUnmount, onMounted, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import { useHostStore } from '@/stores/host'
import type { Tone } from '@/status/present'
import Sparkline from '@/ui/Sparkline.vue'
import { buckets, formatBytes, formatValue, valuesOf } from '@/utils/host'

const { t } = useI18n()
const host = useHostStore()
let stop: (() => void) | null = null
/** The thresholds the cards turn yellow at: the alert rules' settings, or their defaults. */
const limits = reactive({ cpu: 95, memAvailable: 10, disk: 90 })
onMounted(() => {
  stop = host.watch('overview')
  void api
    .listAlertRules()
    .then((r) => {
      const p = (name: string, key: string): number | null => {
        const v = r.items.find((x) => x.name === name)?.params?.[key]
        return typeof v === 'number' ? v : null
      }
      limits.cpu = p('host_cpu_saturated', 'percent') ?? limits.cpu
      limits.memAvailable = p('host_memory_low', 'warning_available_percent') ?? limits.memAvailable
      limits.disk = p('disk_usage', 'warning_percent') ?? limits.disk
    })
    .catch(() => {})
})
onBeforeUnmount(() => stop?.())

const snap = computed(() => (host.scope === 'overview' ? host.current : null))
const r = computed(() => (host.scope === 'overview' ? host.series : null))
const curve = (key: string) => buckets(valuesOf(r.value, key), 24)

interface Tile {
  key: string
  hash: string
  label: string
  value: string
  sub: string
  values: Array<number | null>
  tone: 'accent' | Tone
}

const tiles = computed<Tile[]>(() => {
  const s = snap.value
  if (!s || !s.supported || !s.cpu || !s.memory) return []
  const out: Tile[] = []
  const cpu = s.cpu.total_percent
  out.push({
    key: 'cpu',
    hash: '#cpu',
    label: t('resources.overview.cpu'),
    value: cpu === undefined ? t('resources.collecting') : formatValue(cpu, 'percent'),
    sub: s.cpu.load ? t('resources.overview.load', { v: formatValue(s.cpu.load.one, 'load') }) : '',
    values: curve('cpu.total'),
    tone: cpu !== undefined && cpu > limits.cpu ? 'warn' : 'accent',
  })
  const m = s.memory
  const availPct = m.total_bytes ? (m.available_bytes / m.total_bytes) * 100 : 100
  out.push({
    key: 'memory',
    hash: '#memory',
    label: t('resources.overview.memory'),
    value: formatValue(m.total_bytes ? (m.used_bytes / m.total_bytes) * 100 : 0, 'percent'),
    sub: t('resources.overview.available', { v: formatBytes(m.available_bytes) }),
    values: curve('mem.used'),
    tone: availPct < limits.memAvailable ? 'warn' : 'accent',
  })
  if (s.gpu_detected) {
    const g = s.gpus.find((x) => x.state === 'ok') ?? s.gpus[0]
    if (g) {
      const problem = g.state === 'driver_error' || g.state === 'stale'
      out.push({
        key: 'gpu',
        hash: '#gpu',
        label: t('resources.overview.gpu'),
        value:
          g.state === 'ok' && g.utilization_percent !== undefined
            ? formatValue(g.utilization_percent, 'percent')
            : t(`resources.gpu.state.${g.state}`),
        sub:
          g.state === 'ok' && g.temperature_celsius !== undefined
            ? `${g.name} · ${formatValue(g.temperature_celsius, 'celsius')}`
            : g.name,
        values: g.state === 'ok' ? curve(`gpu.util{${g.id}}`) : [],
        tone: problem ? 'warn' : g.state === 'no_metrics' ? 'muted' : 'accent',
      })
    }
  }
  const worst = [...s.disks].sort((a, b) => b.percent - a.percent)[0]
  if (worst)
    out.push({
      key: 'disk',
      hash: '#disk',
      label: t('resources.overview.disk'),
      value: formatValue(worst.percent, 'percent'),
      sub: t('resources.overview.diskSub', {
        mount: worst.mount,
        free: formatBytes(worst.total_bytes - worst.used_bytes),
      }),
      values: curve(`disk.used{${worst.mount}}`),
      tone: worst.percent >= limits.disk ? 'warn' : 'accent',
    })
  const bat = s.power.batteries[0]
  if (bat) {
    const onBattery =
      s.power.ac_online === false || (s.power.ac_online === undefined && bat.status === 'discharging')
    out.push({
      key: 'power',
      hash: '#power',
      label: t('resources.overview.power'),
      value: bat.capacity_percent === undefined ? '—' : `${bat.capacity_percent}%`,
      sub: onBattery ? t('resources.overview.onBattery') : t('resources.overview.onAC'),
      values: curve(`battery.capacity{${bat.name}}`),
      tone: onBattery ? 'warn' : 'accent',
    })
  }
  return out
})
</script>

<template>
  <nav v-if="tiles.length" class="hostrow" :aria-label="t('resources.overview.label')" data-host-row>
    <RouterLink
      v-for="tile in tiles"
      :key="tile.key"
      :to="{ name: 'resources', hash: tile.hash }"
      class="tile"
      :class="`tone-${tile.tone}`"
      :data-host-tile="tile.key"
    >
      <span class="label">{{ tile.label }}</span>
      <span class="value mono">{{ tile.value }}</span>
      <span class="sub">{{ tile.sub }}</span>
      <Sparkline class="spark" :values="tile.values" :tone="tile.tone" :width="96" :height="24" />
    </RouterLink>
  </nav>
</template>

<style scoped>
.hostrow {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(10.625rem, 1fr));
  gap: 0.625rem;
}
.tile {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  grid-template-areas:
    'label spark'
    'value spark'
    'sub sub';
  gap: 2px 0.5rem;
  padding: 0.75rem 0.875rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--card);
  color: var(--text);
  text-decoration: none;
  transition: border-color var(--ease);
}
.tile:hover,
.tile:focus-visible {
  border-color: var(--accent-line);
}
.label {
  grid-area: label;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.value {
  grid-area: value;
  font-size: var(--fs-lg);
  font-weight: 600;
}
.tone-warn .value {
  color: var(--warn);
}
.sub {
  grid-area: sub;
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-2);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.spark {
  grid-area: spark;
  align-self: center;
}
@media (max-width: 47.9375em) {
  .hostrow {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.5rem;
  }
}
</style>
